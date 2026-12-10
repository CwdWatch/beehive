package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// workerModelCatalog builds the picker's registry snapshot from current configuration.
func (w *Worker) workerModelCatalog(engine *AgentSessionEngine) *ModelCatalogHandler {
	operations := workerCatalogOperations{w: w, engine: engine, registry: workerModelRegistry(w.Config.AgentDir)}
	return &ModelCatalogHandler{Policy: engine.modelSelectionPolicy(), Operations: operations}
}

type workerCatalogOperations struct {
	w        *Worker
	engine   *AgentSessionEngine
	registry *core.ModelRegistry
}

func (o workerCatalogOperations) RequireCreated(c string) error { return o.w.requireCreated(c) }
func (o workerCatalogOperations) AllModels() []CatalogModel {
	return catalogModels(o.registry.GetAll())
}
func (o workerCatalogOperations) AvailableModels() []CatalogModel {
	return catalogModels(o.registry.GetAvailable())
}
func catalogModels(models []types.Model) []CatalogModel {
	out := make([]CatalogModel, 0, len(models))
	for _, m := range models {
		raw, _ := json.Marshal(m)
		out = append(out, CatalogModel{Provider: m.Provider, ID: m.ID, Raw: raw, model: m})
	}
	return out
}
func (o workerCatalogOperations) DaybreakTarget(m CatalogModel) bool {
	return ai.IsCodexDaybreakTarget(m.model)
}
func (o workerCatalogOperations) DaybreakLogin(model CatalogModel) (string, bool) {
	auth := o.engine.ResolveRequestAuth(model.model)
	if !auth.OK || auth.APIKey == nil || *auth.APIKey == "" {
		return "", false
	}
	return *auth.APIKey, true
}
func (o workerCatalogOperations) DaybreakModelIDs(token string) []string {
	return ai.CodexDaybreakModelIDs(context.Background(), token)
}

// HandleGetModelCatalog returns the canonical, allowlist-filtered model picker.
func (w *Worker) HandleGetModelCatalog() DaemonResponse {
	e, ok := w.Engine.(*AgentSessionEngine)
	if !ok {
		return responseFailure(nil, "get_model_catalog", "model registry is unavailable", nil)
	}
	return workerHandlerResponse("get_model_catalog", w.workerModelCatalog(e).HandleGetModelCatalog())
}

// HandleGetAvailableModels returns authenticated models allowed by global settings.
func (w *Worker) HandleGetAvailableModels() DaemonResponse {
	const c = "get_available_models"
	if err := w.requireCreated(c); err != nil {
		return responseFailure(nil, c, err.Error(), nil)
	}
	policy := LoadModelAllowlist(w.coreSnapshot().CWD, w.Config.AgentDir)
	available := workerModelRegistry(w.Config.AgentDir).GetAvailable()
	models := make([]types.Model, 0, len(available))
	for _, model := range available {
		if policy.AllowsModel(model.Provider, model.ID) {
			models = append(models, model)
		}
	}
	return responseSuccess(nil, c, map[string]any{"models": models})
}

// workerModelSwitch builds the switch transaction directly from the live worker and engine.
func (w *Worker) workerModelSwitch(e *AgentSessionEngine) *ModelSwitchController {
	persistEntry := func(kind string, fields map[string]any) error {
		loop, release := w.acquireSessionLoop()
		defer release()
		return loop.Do(context.Background(), func(session *SessionCore) error {
			if session == nil {
				return errors.New("session core is unavailable")
			}
			if session.Store != nil {
				_, err := session.Store.PersistEntry(kind, sessionEntryFields(fields), NowISO())
				return err
			}
			return nil
		})
	}
	settings := func() *core.SettingsManager {
		return core.NewSettingsManager(core.NewFileSettingsStorage(w.coreSnapshot().CWD, w.Config.AgentDir))
	}
	var resolvedRegistry *core.ModelRegistry
	return &ModelSwitchController{
		Gate:           &w.replacementGate,
		RequireCreated: w.requireCreated,
		ResolveModel: func(provider, id string) (*types.Model, string, error) {
			auth := e.requestAuthStore()
			auth.Reload()
			resolvedRegistry = core.NewFileModelRegistry(auth, filepath.Join(w.Config.AgentDir, "models.json"))
			m, err := resolvedRegistry.ResolveSetModelSelection(provider, id)
			if err != nil {
				var selection *core.SetModelSelectionError
				if errors.As(err, &selection) && selection.Unauthenticated {
					return nil, provider, err
				}
				return nil, "", err
			}
			return m, "", nil
		},
		RefuseModel: func(command, provider, id string) (string, bool) {
			policy := e.modelSelectionPolicy()
			if policy.Kind == AllowlistUnrestricted {
				return "", false
			}
			selector := provider + "/" + id
			err := AssertModelAllowed(policy, selector)
			if err == nil {
				return "", false
			}
			return err.Error(), true
		},
		SwitchModel: func(model types.Model) bool {
			if resolvedRegistry != nil {
				e.SetModelRegistry(resolvedRegistry)
			}
			return e.switchResolvedModel(model)
		},
		PersistModelChange: func(provider, id string) error {
			return persistEntry("model_change", map[string]any{"provider": provider, "modelId": id})
		},
		PersistModelDefaults: func(provider, id string) error {
			return settings().SetDefaultModelAndProvider(provider, id)
		},
		ClampServiceTier: w.clampServiceTierForModel,
		PushRoster:       func() { w.PushRosterDelta() },
		PersistThinkingChange: func(level string) error {
			return persistEntry("thinking_level_change", map[string]any{"thinkingLevel": level})
		},
		PersistThinkingDefault: func(level string) error {
			parsed := types.ThinkingLevelFromStr(level)
			if parsed == nil {
				return fmt.Errorf("invalid thinking level %q", level)
			}
			return settings().SetDefaultThinkingLevel(core.ThinkingLevelSettingFromModelLevel(*parsed))
		},
		SwitchThinking: func(level string) (string, bool) {
			if !e.SwitchThinkingLevel(level) {
				return "", false
			}
			return e.EffectiveThinkingLevel(), true
		},
		CurrentThinking:        e.EffectiveThinkingLevel,
		ModelSupportsReasoning: func() bool { m, err := e.SessionModel(); return err == nil && m.Reasoning },
	}
}

// clampServiceTierForModel degrades an unsupported tier preference for the live model and
// moves the active tier and the engine's request slot together.
func (w *Worker) clampServiceTierForModel() {
	e, ok := w.Engine.(*AgentSessionEngine)
	if !ok {
		return
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	var preferred *string
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return errors.New("session core is unavailable")
		}
		preferred = cloneString(session.ServiceTier)
		return nil
	}); err != nil {
		slogDaemonError("read service tier", err)
		return
	}
	var model types.Model
	var modelErr error
	if preferred != nil && *preferred != string(types.ServiceTierDefault) {
		model, modelErr = e.SessionModel()
	}
	var clamped *types.ServiceTier
	var changed bool
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return errors.New("session core is unavailable")
		}
		if (preferred == nil) != (session.ServiceTier == nil) || preferred != nil && *preferred != *session.ServiceTier {
			return errors.New("service tier changed during model resolution")
		}
		if session.ServiceTier != nil {
			tier := types.ServiceTier(*session.ServiceTier)
			clamped = &tier
			if tier != types.ServiceTierDefault && (modelErr != nil || !types.SupportsServiceTier(&model, tier)) {
				fallback := types.ServiceTierDefault
				clamped = &fallback
			}
		}
		previous := session.ActiveServiceTier
		session.ActiveServiceTier = nil
		if clamped != nil {
			value := string(*clamped)
			session.ActiveServiceTier = &value
		}
		e.ConfigureServiceTier(clamped)
		changed = (previous == nil) != (clamped == nil) || previous != nil && clamped != nil && *previous != string(*clamped)
		return nil
	}); err != nil {
		slogDaemonError("clamp service tier", err)
		return
	}
	if changed {
		wire := "auto"
		if clamped != nil {
			wire = string(*clamped)
		}
		w.emitEngineWorkerEvent(map[string]any{"type": "service_tier_changed", "serviceTier": wire})
	}
}

// reseedServiceTierForReplacement re-seeds the tier like a create: the file's service-tier row,
// else the settings default, then re-clamps for the replacement's model.
func (w *Worker) reseedServiceTierForReplacement() {
	loop, release := w.acquireSessionLoop()
	defer release()
	var cwd string
	var restored *string
	var hasRestored bool
	var source *SessionFile
	var generation string
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return errors.New("session core is unavailable")
		}
		cwd, source, generation = session.CWD, session.Store, session.Generation
		if source != nil && source.HasServiceTier() {
			hasRestored = true
			var tier *string
			if json.Unmarshal(source.RestoredSettings().ServiceTier, &tier) == nil {
				restored = tier
			}
		}
		return nil
	}); err != nil {
		slogDaemonError("read replacement service tier", err)
		return
	}
	if !hasRestored {
		value := string(core.NewSettingsManager(core.NewFileSettingsStorage(cwd, w.Config.AgentDir)).GetDefaultServiceTier())
		restored = &value
	}
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || session.Store != source || session.Generation != generation {
			return errors.New("session changed while restoring service tier")
		}
		session.ServiceTier = restored
		return nil
	}); err != nil {
		slogDaemonError("restore service tier", err)
		return
	}
	w.clampServiceTierForModel()
}
func (w *Worker) HandleSetModel(payload json.RawMessage) DaemonResponse {
	const c = "set_model"
	e, ok := w.Engine.(*AgentSessionEngine)
	if !ok {
		return responseFailure(nil, c, "This session does not support model switching", nil)
	}
	r := w.workerModelSwitch(e).SetModel(payload)
	if !r.Success {
		return responseFailure(nil, c, r.Error, r.ErrorInfo)
	}
	return responseSuccess(nil, c, r.Data)
}
func (w *Worker) HandleSetThinkingLevel(payload json.RawMessage) DaemonResponse {
	const c = "set_thinking_level"
	e, ok := w.Engine.(*AgentSessionEngine)
	if !ok {
		return responseFailure(nil, c, "This session does not support thinking levels", nil)
	}
	r := w.workerModelSwitch(e).SetThinkingLevel(payload)
	if !r.Success {
		return responseFailure(nil, c, r.Error, r.ErrorInfo)
	}
	return responseSuccess(nil, c, r.Data)
}

func (w *Worker) builtSessionEngine() *BuiltHandles {
	engine, ok := w.Engine.(*AgentSessionEngine)
	if !ok {
		return nil
	}
	return engine.BuiltHandles()
}

// State adapter methods expose already-shaped worker snapshots to dispatch.
func responseDataRaw(r DaemonResponse) (json.RawMessage, error) {
	if err := responseError(r); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(r.Data)
	return raw, err
}
func (w *Worker) workerStateGetters() StateGetterCallbacks {
	return StateGetterCallbacks{
		RequireCreated: w.requireCreated,
		ConnectionState: func() (ConnectionStateInputs, error) {
			r := w.HandleGetConnectionState()
			if err := responseError(r); err != nil {
				return ConnectionStateInputs{}, err
			}
			b, err := json.Marshal(r.Data)
			if err != nil {
				return ConnectionStateInputs{}, err
			}
			var values map[string]json.RawMessage
			if err = json.Unmarshal(b, &values); err != nil {
				return ConnectionStateInputs{}, err
			}
			return ConnectionStateInputs{Values: values}, nil
		},
		SessionContext:    func() (json.RawMessage, error) { return responseDataRaw(w.HandleGetSessionContext()) },
		RLMMaxDepthStatus: func() (json.RawMessage, error) { return responseDataRaw(w.HandleGetRLMMaxDepthStatus()) },
		AvailableModels:   func() (json.RawMessage, error) { return responseDataRaw(w.HandleGetAvailableModels()) },
		Commands: func(ctx context.Context) (json.RawMessage, error) {
			engine, ok := w.Engine.(*AgentSessionEngine)
			if !ok {
				return nil, fmt.Errorf("commands unavailable")
			}
			built := engine.BuiltHandles()
			if built == nil || built.Session == nil {
				model, err := engine.ResolveModel()
				if err != nil {
					return json.Marshal(map[string]any{"commands": []any{}})
				}
				if err := engine.EnsureCoreSessionAsync(ctx, model); err != nil {
					return json.Marshal(map[string]any{"commands": []any{}})
				}
				built = engine.BuiltHandles()
			}
			if built == nil || built.Session == nil {
				return json.Marshal(map[string]any{"commands": []any{}})
			}
			session := built.Session
			commands := make([]map[string]any, 0, len(session.PromptTemplates)+len(session.Skills))
			for _, template := range session.PromptTemplates {
				command := map[string]any{"name": template.Name, "source": "prompt", "sourceInfo": template.SourceInfo}
				if template.ArgumentHint != nil {
					command["argumentHint"] = *template.ArgumentHint
				}
				if template.Description != "" {
					command["description"] = template.Description
				}
				commands = append(commands, command)
			}
			for _, skill := range session.Skills {
				command := map[string]any{"name": "skill:" + skill.Name, "source": "skill", "sourceInfo": skill.SourceInfo}
				if skill.Description != "" {
					command["description"] = skill.Description
				}
				commands = append(commands, command)
			}
			return json.Marshal(map[string]any{"commands": commands})
		},
		ResourceSnapshot: func(context.Context) (json.RawMessage, error) {
			engine, ok := w.Engine.(*AgentSessionEngine)
			if !ok {
				return nil, fmt.Errorf("resource snapshot unavailable")
			}
			built := engine.BuiltHandles()
			if built == nil || built.Session == nil || built.Session.Session == nil || built.Session.Session.Session == nil {
				return json.Marshal(EmptyResourceSnapshot())
			}
			session := built.Session
			sessionID := session.Session.Session.GetSessionID()
			cwd := engine.CWD()
			skills := make([]map[string]any, 0, len(session.Skills))
			for _, skill := range session.Skills {
				entry := map[string]any{"name": skill.Name, "filePath": skill.FilePath, "sourceInfo": skill.SourceInfo}
				if skill.Description != "" {
					entry["description"] = skill.Description
				}
				if artifact := ArtifactReference(sessionID, cwd, "skill", skill.FilePath); artifact != nil {
					entry["artifact"] = artifact
				}
				skills = append(skills, entry)
			}
			prompts := make([]map[string]any, 0, len(session.PromptTemplates))
			for _, template := range session.PromptTemplates {
				entry := map[string]any{"name": template.Name, "filePath": template.FilePath, "sourceInfo": template.SourceInfo}
				if template.Description != "" {
					entry["description"] = template.Description
				}
				if template.ArgumentHint != nil {
					entry["argumentHint"] = *template.ArgumentHint
				}
				if artifact := ArtifactReference(sessionID, cwd, "prompt", template.FilePath); artifact != nil {
					entry["artifact"] = artifact
				}
				prompts = append(prompts, entry)
			}
			contextFiles := make([]map[string]any, 0, len(session.AgentsFiles))
			for _, file := range session.AgentsFiles {
				entry := map[string]any{"path": file.Path}
				if artifact := ArtifactReference(sessionID, cwd, "context_file", file.Path); artifact != nil {
					entry["artifact"] = artifact
				}
				contextFiles = append(contextFiles, entry)
			}
			skillDiagnostics := session.SkillDiagnostics
			if skillDiagnostics == nil {
				skillDiagnostics = []core.ResourceDiagnostic{}
			}
			snapshot := map[string]any{
				"contextFiles": contextFiles,
				"skills":       skills,
				"prompts":      prompts,
				"diagnostics":  map[string]any{"skills": skillDiagnostics, "prompts": []any{}},
			}
			return json.Marshal(snapshot)
		},
		RLMChildren: func(context.Context) ([]json.RawMessage, error) {
			engine, ok := w.Engine.(*AgentSessionEngine)
			if !ok {
				return nil, fmt.Errorf("RLM children unavailable")
			}
			host, err := engine.WorkflowHost()
			if err != nil {
				return nil, err
			}
			children := host.ChildSnapshots()
			nowMS := uint64(time.Now().UnixMilli())
			rows := make([]json.RawMessage, 0, len(children))
			for _, child := range children {
				raw, err := json.Marshal(child.Entry(nowMS))
				if err != nil {
					return nil, err
				}
				rows = append(rows, raw)
			}
			return rows, nil
		},
		SystemPrompt: func(ctx context.Context) (string, error) {
			built, err := w.ensureBuiltSession(ctx)
			if err != nil {
				return "", err
			}
			if built == nil || built.Session == nil || built.Session.Session == nil || built.Session.Session.Agent == nil {
				return "", fmt.Errorf("system prompt unavailable")
			}
			return built.Session.Session.Agent.State().SystemPrompt, nil
		},
		ToolDefinition: func(_ context.Context, name string) (json.RawMessage, bool, error) {
			built := w.builtSessionEngine()
			if built == nil || built.Session == nil || built.Session.Session == nil || built.Session.Session.Agent == nil {
				return nil, false, fmt.Errorf("tool definitions unavailable")
			}
			for _, tool := range built.Session.Session.Agent.State().Tools {
				if tool.Name() == name {
					label := tool.Name()
					if labelled, ok := tool.(interface{ Label() string }); ok {
						label = labelled.Label()
					}
					raw, err := json.Marshal(map[string]any{"name": tool.Name(), "label": label, "description": tool.Description(), "parameters": tool.Parameters()})
					return raw, true, err
				}
			}
			return nil, false, nil
		},
		PromptSegmentsQuery: func(ctx context.Context, edit json.RawMessage) (json.RawMessage, error) {
			built, err := w.ensureBuiltSession(ctx)
			if err != nil {
				return nil, err
			}
			if built == nil || built.Session == nil || built.Session.Session == nil || built.Session.Session.PromptSegments == nil {
				return nil, fmt.Errorf("prompt segments unavailable")
			}
			var segmentEdit *core.PromptSegmentEdit
			if len(edit) > 0 && string(edit) != "null" {
				var request types.PromptSegmentEdit
				if err := json.Unmarshal(edit, &request); err != nil {
					return nil, err
				}
				segmentEdit = &core.PromptSegmentEdit{Kind: request.Op, Name: request.Name, Body: request.Body}
			}
			segments, err := built.Session.Session.EditPromptSegments(segmentEdit)
			if err != nil {
				return nil, err
			}
			rows := make([]types.SessionPromptSegment, 0, len(segments))
			for _, segment := range segments {
				rows = append(rows, types.SessionPromptSegment{Name: segment.Name, Body: segment.Body, State: types.PromptSegmentState(segment.State)})
			}
			return json.Marshal(rows)
		},
	}
}
func (w *Worker) ensureBuiltSession(ctx context.Context) (*BuiltHandles, error) {
	engine, ok := w.Engine.(*AgentSessionEngine)
	if !ok {
		return nil, fmt.Errorf("session engine unavailable")
	}
	if built := engine.BuiltHandles(); built != nil && built.Session != nil {
		return built, nil
	}
	model, err := engine.ResolveModel()
	if err != nil {
		return nil, err
	}
	if err := engine.EnsureCoreSessionAsync(ctx, model); err != nil {
		return nil, err
	}
	return engine.BuiltHandles(), nil
}

func workerStateGetterResponse(r StateGetterResponse) DaemonResponse {
	switch r.Type {
	case "success":
		return responseSuccess(nil, r.Command, r.Data)
	case "failure":
		return responseFailure(nil, r.Command, r.Error, r.Data)
	default:
		return responseFailure(nil, r.Command, "invalid state getter response", nil)
	}
}

func responseError(r DaemonResponse) error {
	if r.Type == "success" {
		return nil
	}
	if r.Error == nil {
		return fmt.Errorf("worker command failed")
	}
	return fmt.Errorf("%s", *r.Error)
}

var _ = core.SetModelSelectionError{}
