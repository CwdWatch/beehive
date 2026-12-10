package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// EngineModelSelection is the provider/model choice established at create time.
type EngineModelSelection struct {
	Provider *string `json:"provider,omitempty"`
	Model    *string `json:"model,omitempty"`
	APIKey   *string `json:"apiKey,omitempty"`
	Thinking *string `json:"thinking,omitempty"`
}

// ModelSelectionState keeps immutable create-time defaults separate from live changes.
type ModelSelectionState struct {
	published         atomic.Pointer[modelSelectionSnapshot]
	mu                sync.RWMutex
	initial           EngineModelSelection
	current           EngineModelSelection
	effectiveThinking *string
}

type modelSelectionSnapshot struct {
	current              EngineModelSelection
	effectiveThinking    string
	hasEffectiveThinking bool
}

func (s *ModelSelectionState) publishLocked() {
	snap := &modelSelectionSnapshot{current: cloneModelSelection(s.current)}
	if s.effectiveThinking != nil {
		snap.effectiveThinking = *s.effectiveThinking
		snap.hasEffectiveThinking = true
	}
	s.published.Store(snap)
}

// NewModelSelectionState initializes both current and restore-fallback selection.
func NewModelSelectionState(selection EngineModelSelection) *ModelSelectionState {
	copy := cloneModelSelection(selection)
	state := &ModelSelectionState{initial: copy, current: cloneModelSelection(copy)}
	state.publishLocked()
	return state
}

func cloneModelSelection(value EngineModelSelection) EngineModelSelection {
	clone := func(p *string) *string {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	return EngineModelSelection{Provider: clone(value.Provider), Model: clone(value.Model), APIKey: clone(value.APIKey), Thinking: clone(value.Thinking)}
}

// Current returns the active selection snapshot.
func (s *ModelSelectionState) Current() EngineModelSelection {
	if snapshot := s.published.Load(); snapshot != nil {
		return cloneModelSelection(snapshot.current)
	}
	return EngineModelSelection{}
}

// Configure replaces explicitly supplied fields; omitted values retain current configuration.
func (s *ModelSelectionState) Configure(update EngineModelSelection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.publishLocked()
	mergeModelSelection(&s.current, update)
	if update.Thinking != nil || update.Provider != nil || update.Model != nil {
		s.effectiveThinking = nil
	}
}

// ConfigureCreate merges the create-time flags and makes them the new fallback.
func (s *ModelSelectionState) ConfigureCreate(update EngineModelSelection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.publishLocked()
	mergeModelSelection(&s.current, update)
	s.initial = cloneModelSelection(s.current)
	s.effectiveThinking = nil
}

// Initial returns the immutable fallback model selection.
func (s *ModelSelectionState) Initial() EngineModelSelection {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneModelSelection(s.initial)
}

func mergeModelSelection(current *EngineModelSelection, update EngineModelSelection) {
	clone := func(p *string) *string {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	if update.Provider != nil {
		current.Provider = clone(update.Provider)
	}
	if update.Model != nil {
		current.Model = clone(update.Model)
	}
	if update.APIKey != nil {
		current.APIKey = clone(update.APIKey)
	}
	if update.Thinking != nil {
		current.Thinking = clone(update.Thinking)
	}
}

func (s *ModelSelectionState) restoreSelection(selection EngineModelSelection, thinking string, cached bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.publishLocked()
	s.current = cloneModelSelection(selection)
	s.effectiveThinking = nil
	if cached {
		s.effectiveThinking = &thinking
	}
}

// Restore resets to the create-time fallback and invalidates model-specific thinking resolution.
func (s *ModelSelectionState) Restore() {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.publishLocked()
	s.current = cloneModelSelection(s.initial)
	s.effectiveThinking = nil
}

// CacheEffectiveThinking stores the resolved, model-clamped level.
func (s *ModelSelectionState) CacheEffectiveThinking(level string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.publishLocked()
	s.effectiveThinking = &level
}

// InvalidateEffectiveThinking drops a model-specific resolution after scope changes.
func (s *ModelSelectionState) InvalidateEffectiveThinking() {
	s.mu.Lock()
	s.effectiveThinking = nil
	s.publishLocked()
	s.mu.Unlock()
}

// EffectiveThinking returns the cached resolved level, if any.
func (s *ModelSelectionState) EffectiveThinking() (string, bool) {
	if snapshot := s.published.Load(); snapshot != nil {
		return snapshot.effectiveThinking, snapshot.hasEffectiveThinking
	}
	return "", false
}

// restoredModelResolution applies a restore decision only to the session file that produced it.
func (e *AgentSessionEngine) restoredModelResolution(registry *core.ModelRegistry) *types.Model {
	e.restoredModelMu.RLock()
	decision := e.restoredModel
	e.restoredModelMu.RUnlock()
	if decision == nil || decision.Provider == nil || decision.Model == nil {
		return nil
	}
	path := e.SessionFile()
	if path == nil || decision.SessionFile != *path {
		return nil
	}
	return core.FindExactModelReferenceMatch(*decision.Provider+"/"+*decision.Model, registry.GetAll())
}

func (e *AgentSessionEngine) childPolicyIdentity() ParentIdentity {
	var selection EngineModelSelection
	if e.modelSelection != nil {
		selection = e.modelSelection.Current()
	}
	var model *string
	if selection.Model != nil {
		value := *selection.Model
		if selection.Provider != nil {
			value = *selection.Provider + "/" + value
		}
		model = &value
	}
	cwd := e.CWD()
	identity := e.children.Identity()
	identity.RLMDepth = e.rlmDepth.Load()
	identity.RLMMaxDepth = e.rlmMaxDepthValue()
	identity.Model = model
	identity.CWD = &cwd
	identity.SessionFile = e.SessionFile()
	identity.Thinking = selection.Thinking
	return identity
}

func (e *AgentSessionEngine) syncChildModelPolicy() {
	if e.children == nil {
		return
	}
	identity := e.childPolicyIdentity()
	e.modelRegistryMu.RLock()
	registry := e.modelRegistry
	e.modelRegistryMu.RUnlock()
	allowlist, _, err := PolicyFor(e.config.CWD, e.config.AgentDir, identity.SessionFile, identity.RLMDepth, false)
	if err != nil {
		allowlist = DaemonAllowlist{Kind: AllowlistUnreadable, Reason: err.Error()}
	}
	e.children.SetAgentDir(e.config.AgentDir)
	e.children.SetIdentity(identity)
	e.children.SetModelPolicy(registry, allowlist)
}

// modelSelectionPolicy leaves root sessions unrestricted and applies the resolved family policy to children.
func (e *AgentSessionEngine) modelSelectionPolicy() DaemonAllowlist {
	e.syncChildModelPolicy()
	depth := e.rlmDepth.Load()
	if depth == 0 {
		return DaemonAllowlist{Kind: AllowlistUnrestricted}
	}
	allowlist, _, err := PolicyFor(e.config.CWD, e.config.AgentDir, e.SessionFile(), depth, true)
	if err != nil {
		return DaemonAllowlist{Kind: AllowlistUnreadable, Reason: err.Error()}
	}
	return allowlist
}

// ResolveModel chooses the explicit model, restored model, startup scope, or registry default.
func (e *AgentSessionEngine) ResolveModel() (types.Model, error) {
	if e.config.FauxScript == nil {
		return e.resolveRegistryModel()
	}
	scriptModel, err := e.fauxScriptModel()
	if err != nil {
		return types.Model{}, err
	}
	selection := e.modelSelection.Current()
	namesScriptModel := (selection.Provider == nil || *selection.Provider == scriptModel.Provider) &&
		(selection.Model == nil || *selection.Model == scriptModel.ID)
	if namesScriptModel {
		return scriptModel, nil
	}
	resolved, err := e.resolveRegistryModel()
	if err != nil {
		return types.Model{}, err
	}
	if resolved.Api == "faux" {
		resolved.Api = scriptModel.Api
	}
	return resolved, nil
}

func (e *AgentSessionEngine) resolveRegistryModel() (types.Model, error) {
	e.modelRegistryMu.RLock()
	registry := e.modelRegistry
	e.modelRegistryMu.RUnlock()
	if registry == nil {
		return types.Model{}, errors.New("model registry is not configured")
	}
	all := registry.GetAll()
	selection := e.modelSelection.Current()
	var selected *types.Model
	if selection.Model != nil {
		resolved := core.ResolveCLIModel(selection.Provider, *selection.Model, all)
		if resolved.Error != nil {
			return types.Model{}, errors.New(*resolved.Error)
		}
		selected = resolved.Model
		if selected == nil {
			return types.Model{}, errors.New("No matching model found.")
		}
	} else {
		if restored := e.restoredModelResolution(registry); restored != nil {
			selected = restored
		}
		settings := core.NewSettingsManager(core.NewFileSettingsStorage(e.config.CWD, e.config.AgentDir))
		provider, modelID := settings.GetDefaultProvider(), settings.GetDefaultModel()
		if selected == nil && provider != nil {
			found := false
			for _, model := range all {
				if model.Provider == *provider {
					found = true
					break
				}
			}
			if !found {
				return types.Model{}, fmt.Errorf("Configured default provider %q is unavailable. Check settings.json and models.json.", *provider)
			}
		}
		scope := e.StartupScope()
		if selected == nil && scope != nil && len(scope.ScopedModels) > 0 && !scope.IsContinuing {
			if provider != nil && modelID != nil {
				for i := range scope.ScopedModels {
					model := &scope.ScopedModels[i].Model
					if model.Provider == *provider && model.ID == *modelID {
						selected = model
						break
					}
				}
			}
			if selected == nil {
				selected = &scope.ScopedModels[0].Model
			}
		}
		if selected == nil {
			available := make([]types.Model, 0, len(all))
			for i := range all {
				if registry.HasConfiguredAuth(&all[i]) {
					available = append(available, all[i])
				}
			}
			if provider != nil && modelID != nil {
				for i := range available {
					if available[i].Provider == *provider && available[i].ID == *modelID {
						selected = &available[i]
						break
					}
				}
				if selected == nil {
					selected = core.BuildFallbackModel(*provider, *modelID, available)
				}
			}
			if selected == nil {
				selected = core.FindPreferredDefaultModel(available)
			}
			if selected == nil && len(available) > 0 {
				selected = &available[0]
			}
			if selected == nil && len(all) > 0 {
				selected = &all[0]
			}
		}
		if selected != nil && e.restoredModelResolution(registry) == nil {
			e.recordStartupDefaultFallback(*selected, provider, modelID, scope)
		}
	}
	if selected == nil {
		return types.Model{}, errors.New("no models available. Check your installation or add models to models.json.")
	}
	policy := e.modelSelectionPolicy()
	selector := selected.Provider + "/" + selected.ID
	if err := AssertModelAllowed(policy, selector); err != nil {
		return types.Model{}, err
	}
	return *selected, nil
}

func (e *AgentSessionEngine) recordStartupDefaultFallback(model types.Model, provider, modelID *string, scope *StartupScope) {
	if provider == nil || modelID == nil || scope != nil && scope.IsContinuing || model.Provider == *provider && model.ID == *modelID {
		return
	}
	if scope != nil && len(scope.Patterns) > 0 {
		wanted := false
		for _, scoped := range scope.ScopedModels {
			if scoped.Model.Provider == *provider && scoped.Model.ID == *modelID {
				wanted = true
				break
			}
		}
		if !wanted {
			return
		}
	}
	path := e.SessionFile()
	sessionFile := ""
	if path != nil {
		sessionFile = *path
	}
	e.restoredModelMu.Lock()
	defer e.restoredModelMu.Unlock()
	if e.restoredModel != nil && e.restoredModel.SessionFile == sessionFile {
		return
	}
	message := fmt.Sprintf("Default model %s/%s is not available. Using %s/%s", *provider, *modelID, model.Provider, model.ID)
	fmt.Fprintln(os.Stderr, message)
	e.restoredModel = &RestoredSessionModel{SessionFile: sessionFile, FallbackMessage: &message}
}

type servingModelFacts struct {
	identity [2]string
	model    json.RawMessage
	levels   []string
}

// publishServingModelLocked copies only the wire fields used by summary readers.
func (e *AgentSessionEngine) publishServingModelLocked() {
	model := e.providerTargetModel
	if model != nil && model.Provider == PluginProvider {
		model = e.pluginLastTarget
	}
	if model == nil {
		e.publishedServingModel.Store(nil)
		return
	}
	var identity [2]string
	if e.modelSelection != nil {
		selection := e.modelSelection.Current()
		if selection.Provider != nil {
			identity[0] = *selection.Provider
		}
		if selection.Model != nil {
			identity[1] = *selection.Model
		}
	}
	data, levels := servingModelWire(*model)
	e.publishedServingModel.Store(&servingModelFacts{identity: identity, model: data, levels: levels})
}

func servingModelWire(model types.Model) (json.RawMessage, []string) {
	data := rawJSON(struct {
		ID            string `json:"id"`
		Name          string `json:"name"`
		API           string `json:"api"`
		Provider      string `json:"provider"`
		Reasoning     bool   `json:"reasoning"`
		ContextWindow uint64 `json:"contextWindow"`
	}{model.ID, model.Name, model.Api, model.Provider, model.Reasoning, model.ContextWindow})
	levels := []string{"off"}
	if model.Reasoning {
		levels = make([]string, 0)
		for _, level := range types.GetSupportedThinkingLevels(&model) {
			levels = append(levels, level.WireName())
		}
	}
	return data, levels
}

func sameDaybreakModel(a, b *types.Model) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Provider == b.Provider && a.ID == b.ID && a.Api == b.Api && a.BaseURL == b.BaseURL
}

// SetProviderTargetModel records the model currently serving provider calls.
func (e *AgentSessionEngine) SetProviderTargetModel(model *types.Model) {
	e.liveModelMu.Lock()
	var copy *types.Model
	if model != nil {
		value := *model
		copy = &value
	}
	changed := !sameDaybreakModel(e.providerTargetModel, copy)
	if changed {
		e.daybreakEpoch.Add(1)
	}
	e.providerTargetModel = copy
	e.publishServingModelLocked()
	slot := e.providerTargetSlot
	e.liveModelMu.Unlock()
	if changed && e.daybreakRequested.Load() {
		e.refreshDaybreakAsync()
	}
	if slot == nil {
		return
	}
	slot.Lock()
	if copy == nil {
		slot.Value = nil
	} else {
		target := e.RestoredPrimaryTarget(*copy)
		slot.Value = &target
	}
	slot.Unlock()
}

func (e *AgentSessionEngine) setProviderTargetSlot(slot *core.ProviderTargetSlot) {
	e.liveModelMu.Lock()
	e.providerTargetSlot = slot
	var model *types.Model
	if e.providerTargetModel != nil {
		copy := *e.providerTargetModel
		model = &copy
	}
	e.liveModelMu.Unlock()
	if slot == nil || model == nil {
		return
	}
	slot.Lock()
	target := e.RestoredPrimaryTarget(*model)
	slot.Value = &target
	slot.Unlock()
}

// SetPluginLastTarget records the model most recently selected by a router plugin.
func (e *AgentSessionEngine) SetPluginLastTarget(model *types.Model) {
	e.liveModelMu.Lock()
	changed := !sameDaybreakModel(e.pluginLastTarget, model)
	if changed {
		e.daybreakEpoch.Add(1)
	}
	var target *types.Model
	if model != nil {
		copy := *model
		target = &copy
	}
	e.pluginLastTarget = target
	e.publishServingModelLocked()
	e.liveModelMu.Unlock()
	if changed && e.daybreakRequested.Load() {
		e.refreshDaybreakAsync()
	}
}

// SessionModel returns the live serving model, falling back to startup resolution before the first build.
func (e *AgentSessionEngine) SessionModel() (types.Model, error) {
	e.liveModelMu.RLock()
	model := e.providerTargetModel
	if model != nil {
		copy := *model
		model = &copy
	}
	e.liveModelMu.RUnlock()
	if model == nil {
		resolved, err := e.ResolveModel()
		if err != nil {
			return types.Model{}, err
		}
		return e.servingModel(resolved)
	}
	return e.servingModel(*model)
}

func (e *AgentSessionEngine) servingModel(model types.Model) (types.Model, error) {
	if model.Provider != PluginProvider {
		return model, nil
	}
	e.liveModelMu.RLock()
	defer e.liveModelMu.RUnlock()
	if e.pluginLastTarget == nil {
		return types.Model{}, fmt.Errorf("router model plugin/%s has not routed a turn yet, so it has no model to run this on", model.ID)
	}
	return *e.pluginLastTarget, nil
}

// SupportedThinkingLevels lists model-supported reasoning levels in stable policy order.
func (e *AgentSessionEngine) SupportedThinkingLevels() []string {
	model, err := e.ResolveModel()
	if err != nil {
		return nil
	}
	levels := types.GetSupportedThinkingLevels(&model)
	result := make([]string, 0, len(levels))
	for _, level := range levels {
		result = append(result, level.WireName())
	}
	return result
}

// DaybreakBlue reports whether the live authenticated Codex target supports Daybreak.
func (e *AgentSessionEngine) DaybreakBlue(ctx context.Context) bool {
	model, token, ok := e.DaybreakLogin(ctx)
	return ok && ai.CodexDaybreakBlue(ctx, model, token)
}

// DaybreakLogin resolves credentials for an eligible Codex model.
func (e *AgentSessionEngine) DaybreakLogin(ctx context.Context) (types.Model, string, bool) {
	model, err := e.SessionModel()
	if err != nil || !ai.IsCodexDaybreakTarget(model) {
		return types.Model{}, "", false
	}
	select {
	case <-ctx.Done():
		return types.Model{}, "", false
	default:
	}
	auth := e.ResolveRequestAuth(model)
	key := auth.APIKey
	if !auth.OK || key == nil || *key == "" {
		return types.Model{}, "", false
	}
	return model, *key, true
}

// EffectiveThinkingLevel clamps the explicit level to model support and caches the result.
func (e *AgentSessionEngine) EffectiveThinkingLevel() string {
	if level, ok := e.modelSelection.EffectiveThinking(); ok {
		return level
	}
	model, err := e.ResolveModel()
	if err != nil {
		e.modelSelection.CacheEffectiveThinking(string(types.ThinkingLevelOff))
		return string(types.ThinkingLevelOff)
	}
	selection := e.modelSelection.Current()
	var requested string
	if selection.Thinking != nil {
		requested = *selection.Thinking
	}
	if requested == "" && selection.Model == nil {
		if scope := e.StartupScope(); scope != nil && !scope.IsContinuing {
			for _, scoped := range scope.ScopedModels {
				if scoped.Model.Provider == model.Provider && scoped.Model.ID == model.ID && scoped.ThinkingLevel != nil {
					requested = string(*scoped.ThinkingLevel)
					break
				}
			}
		}
	}
	if requested == "" {
		settings := core.NewSettingsManager(core.NewFileSettingsStorage(e.config.CWD, e.config.AgentDir))
		if configured := settings.GetDefaultThinkingLevel(); configured != nil {
			requested = string(*configured)
		}
	}
	if requested == "" {
		requested = string(types.ThinkingLevelMedium)
	}
	level := types.ThinkingLevelFromStr(requested)
	if level == nil {
		level = types.ThinkingLevelFromStr(string(types.ThinkingLevelMedium))
	}
	resolved := types.ClampThinkingLevel(&model, *level).WireName()
	e.modelSelection.CacheEffectiveThinking(resolved)
	return resolved
}

// fauxModelFromScript registers the scripted verification provider and returns its model.
func fauxModelFromScript(script string) (types.Model, error) {
	parsed, err := ai.ParseFauxScript(json.RawMessage(script))
	if err != nil {
		return types.Model{}, err
	}
	return ai.RegisterFauxProviderFromScript(parsed).GetModel(), nil
}

// SavedSessionContext contains the pinned model and any explicitly saved thinking level.
type SavedSessionContext struct {
	Model    *[2]string
	Thinking *string
}

// SavedSessionContextForFile loads the context persisted in a session file.
func SavedSessionContextForFile(path string) *SavedSessionContext {
	store, err := OpenSessionFileWindowed(path)
	if err != nil {
		return nil
	}
	return SavedSessionContextFromParts(store.RestoredSettings(), store.HasThinkingLevel())
}

// SavedSessionContextFromParts converts persisted settings into the create-flow snapshot.
func SavedSessionContextFromParts(settings RestoredSessionSettings, hasThinkingLevel bool) *SavedSessionContext {
	result := &SavedSessionContext{Model: settings.Model}
	if settings.Model != nil {
		model := *settings.Model
		result.Model = &[2]string{model[0], model[1]}
	}
	if hasThinkingLevel {
		if level := types.ThinkingLevelFromStr(settings.ThinkingLevel); level != nil {
			value := level.WireName()
			result.Thinking = &value
		}
	}
	return result
}

// RestoredPrimaryTarget preserves tier and model while leaving authentication live.
func (e *AgentSessionEngine) RestoredPrimaryTarget(primary types.Model) core.ProviderTarget {
	e.serviceTierMu.RLock()
	var tier *types.ServiceTier
	if e.serviceTier != nil {
		value := *e.serviceTier
		tier = &value
	}
	e.serviceTierMu.RUnlock()
	return core.ProviderTarget{Model: primary, ServiceTier: tier}
}

func (e *AgentSessionEngine) requestAuthStore() *core.AuthStorage {
	e.requestAuthMu.Lock()
	defer e.requestAuthMu.Unlock()
	if e.requestAuth == nil {
		e.requestAuth = core.NewFileAuthStorage(e.config.AgentDir, nil)
	}
	return e.requestAuth
}

// ResolveRequestAuth reloads credentials for the next provider call and applies the create-time key override.
func (e *AgentSessionEngine) ResolveRequestAuth(model types.Model) core.ResolvedRequestAuth {
	auth := e.requestAuthStore()
	auth.Reload()
	if loadErr := auth.LoadError(); loadErr != nil {
		return core.ResolvedRequestAuth{Error: loadErr, RequestModel: &model}
	}
	selection := e.modelSelection.Current()
	if selection.APIKey != nil {
		auth.SetRuntimeAPIKey(model.Provider, *selection.APIKey)
	} else {
		auth.RemoveRuntimeAPIKey(model.Provider)
	}
	e.modelRegistryMu.RLock()
	registry := e.modelRegistry
	e.modelRegistryMu.RUnlock()
	if registry != nil {
		resolved := registry.GetAPIKeyAndHeaders(&model, nil)
		if resolved.APIKey == nil && selection.APIKey == nil {
			if value := ai.GetEnvAPIKey(model.Provider); value != "" {
				auth.SetRuntimeAPIKey(model.Provider, value)
				resolved = registry.GetAPIKeyAndHeaders(&model, nil)
			}
		}
		if resolved.RequestModel == nil {
			copy := model
			resolved.RequestModel = &copy
		}
		return resolved
	}
	key := auth.GetAPIKey(model.Provider)
	if key == nil {
		if value := ai.GetEnvAPIKey(model.Provider); value != "" {
			key = &value
		}
	}
	return core.ResolvedRequestAuth{OK: true, APIKey: key, Headers: model.Headers, RequestModel: &model}
}

// RefreshRejectedRequestAuth refreshes the rejected provider's stored OAuth credential.
func (e *AgentSessionEngine) RefreshRejectedRequestAuth(provider string) error {
	return e.requestAuthStore().RefreshRejectedOAuth(provider)
}

func (e *AgentSessionEngine) recoverRejectedProviderAuth(message *agent.AssistantMessage) core.AuthRecovery {
	if err := e.RefreshRejectedRequestAuth(message.Provider); err != nil {
		return core.AuthRecovery{EndTurn: err.Error()}
	}
	return core.AuthRecovery{Retry: true}
}

// ResolveRequestTarget returns the live model and credential for an out-of-turn model call.
func (e *AgentSessionEngine) ResolveRequestTarget(model types.Model) (types.Model, *string) {
	resolution := e.ResolveRequestAuth(model)
	if !resolution.OK {
		return model, nil
	}
	if resolution.RequestModel != nil {
		model = *resolution.RequestModel
	}
	return model, resolution.APIKey
}

// RebuildRequestAuthRegistry refreshes the retained credential store after a model change.
func (e *AgentSessionEngine) RebuildRequestAuthRegistry() {
	e.requestAuthStore().Reload()
	e.invalidateDaybreak()
}

// SwitchThinkingLevel configures the requested level and applies its clamped value to the live agent.
func (e *AgentSessionEngine) SwitchThinkingLevel(level string) bool {
	if level == "" {
		return false
	}
	e.modelSelection.Configure(EngineModelSelection{Thinking: &level})
	effective := e.EffectiveThinkingLevel()
	if model, err := e.ResolveModel(); err == nil {
		e.modelRegistryMu.RLock()
		apply := e.modelApply
		e.modelRegistryMu.RUnlock()
		if apply != nil {
			_ = apply(model, effective)
		}
	}
	if handles := e.LiveHandles(); handles != nil && handles.TurnAgent != nil {
		handles.TurnAgent.SetThinkingLevel(agent.ThinkingLevel(effective))
	}
	return true
}
