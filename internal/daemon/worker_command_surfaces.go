package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// workerModelCatalog adapts the live engine registry to the picker command contract.
func (w *Worker) workerModelCatalog(engine *AgentSessionEngine) *ModelCatalogHandler {
	return &ModelCatalogHandler{Policy: engine.modelSelectionPolicy(), Operations: workerCatalogOperations{w: w, engine: engine}}
}

type workerCatalogOperations struct {
	w      *Worker
	engine *AgentSessionEngine
}

func (o workerCatalogOperations) RequireCreated(c string) error { return o.w.requireCreated(c) }
func (o workerCatalogOperations) AllModels() []CatalogModel     { return catalogModels(o.engine, false) }
func (o workerCatalogOperations) AvailableModels() []CatalogModel {
	return catalogModels(o.engine, true)
}
func catalogModels(e *AgentSessionEngine, available bool) []CatalogModel {
	e.modelRegistryMu.RLock()
	r := e.modelRegistry
	e.modelRegistryMu.RUnlock()
	if r == nil {
		return nil
	}
	models := r.GetAll()
	if available {
		models = r.GetAvailable()
	}
	out := make([]CatalogModel, 0, len(models))
	for _, m := range models {
		raw, _ := json.Marshal(m)
		out = append(out, CatalogModel{Provider: m.Provider, ID: m.ID, Raw: raw})
	}
	return out
}
func (o workerCatalogOperations) DaybreakEnabled() bool {
	return o.engine.DaybreakBlue(context.Background())
}
func (o workerCatalogOperations) DaybreakTarget(m CatalogModel) bool {
	return ai.IsCodexDaybreakTarget(types.Model{Provider: m.Provider, ID: m.ID})
}
func (o workerCatalogOperations) DaybreakLogin(provider string) (string, bool) {
	m, t, ok := o.engine.DaybreakLogin(context.Background())
	return t, ok && m.Provider == provider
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

// HandleGetAvailableModels returns the engine's currently authenticated models.
func (w *Worker) HandleGetAvailableModels() DaemonResponse {
	const c = "get_available_models"
	if err := w.requireCreated(c); err != nil {
		return responseFailure(nil, c, err.Error(), nil)
	}
	e, ok := w.Engine.(*AgentSessionEngine)
	if !ok {
		return responseFailure(nil, c, "available models unavailable", nil)
	}
	e.modelRegistryMu.RLock()
	r := e.modelRegistry
	e.modelRegistryMu.RUnlock()
	if r == nil {
		return responseFailure(nil, c, "available models unavailable", nil)
	}
	b, err := json.Marshal(r.GetAvailable())
	if err != nil {
		return responseFailure(nil, c, err.Error(), nil)
	}
	return responseSuccess(nil, c, json.RawMessage(b))
}

// workerModelSwitch builds the switch transaction directly from the live worker and engine.
func (w *Worker) workerModelSwitch(e *AgentSessionEngine) *ModelSwitchController {
	return &ModelSwitchController{
		RequireCreated: w.requireCreated,
		ResolveModel: func(provider, id string) (json.RawMessage, string, error) {
			e.modelRegistryMu.RLock()
			r := e.modelRegistry
			e.modelRegistryMu.RUnlock()
			if r == nil {
				return nil, "", fmt.Errorf("model registry is unavailable")
			}
			m, err := r.ResolveSetModelSelection(provider, id)
			if err != nil {
				var selection *core.SetModelSelectionError
				if errors.As(err, &selection) && selection.Unauthenticated {
					return nil, provider, err
				}
				return nil, "", err
			}
			raw, err := json.Marshal(m)
			return raw, "", err
		},
		SwitchModel: func(provider, id string) bool {
			return e.SwitchModel(EngineModelSelection{Provider: &provider, Model: &id})
		},
		PersistModelChange: func(provider, id string) error {
			w.Mu.Lock()
			defer w.Mu.Unlock()
			if w.Core == nil || w.Core.Store == nil {
				return fmt.Errorf("session store unavailable")
			}
			w.Core.Store.AppendModelChange(provider, id)
			return nil
		},
		PersistThinkingChange: func(level string) error {
			w.Mu.Lock()
			defer w.Mu.Unlock()
			if w.Core == nil || w.Core.Store == nil {
				return fmt.Errorf("session store unavailable")
			}
			w.Core.Store.AppendThinkingLevelChange(level)
			return nil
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
		RLMChildren: func(context.Context) ([]json.RawMessage, error) {
			engine, ok := w.Engine.(*AgentSessionEngine)
			if !ok {
				return nil, fmt.Errorf("RLM children unavailable")
			}
			host, err := engine.WorkflowHost()
			if err != nil {
				return nil, err
			}
			entries, err := host.ListSubagents()
			if err != nil {
				return nil, err
			}
			rows := make([]json.RawMessage, 0, len(entries))
			for _, entry := range entries {
				raw, err := json.Marshal(entry)
				if err != nil {
					return nil, err
				}
				rows = append(rows, raw)
			}
			return rows, nil
		},
		SystemPrompt: func(context.Context) (string, error) {
			built := w.builtSessionEngine()
			if built == nil || built.Session == nil {
				return "", fmt.Errorf("system prompt unavailable")
			}
			return built.Session.SystemPrompt, nil
		},
		ToolDefinition: func(_ context.Context, name string) (json.RawMessage, bool, error) {
			built := w.builtSessionEngine()
			if built == nil || built.Session == nil || built.Session.Session == nil || built.Session.Session.Agent == nil {
				return nil, false, fmt.Errorf("tool definitions unavailable")
			}
			for _, tool := range built.Session.Session.Agent.State().Tools {
				if tool.Name() == name || tool.AcceptsAlias(name) {
					raw, err := json.Marshal(map[string]any{"name": tool.Name(), "description": tool.Description(), "parameters": tool.Parameters()})
					return raw, true, err
				}
			}
			return nil, false, nil
		},
		PromptSegments: func(_ context.Context, edit json.RawMessage) (json.RawMessage, error) {
			built := w.builtSessionEngine()
			if built == nil || built.Session == nil || built.Session.Session == nil || built.Session.Session.PromptSegments == nil {
				return nil, fmt.Errorf("prompt segments unavailable")
			}
			if len(edit) > 0 && string(edit) != "null" {
				var request struct {
					Kind string `json:"kind"`
					Name string `json:"name"`
					Body string `json:"body"`
				}
				if err := json.Unmarshal(edit, &request); err != nil {
					return nil, err
				}
				if err := built.Session.Session.PromptSegments.Edit(core.PromptSegmentEdit{Kind: request.Kind, Name: request.Name, Body: request.Body}); err != nil {
					return nil, err
				}
			}
			return json.Marshal(built.Session.Session.PromptSegments.List())
		},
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
