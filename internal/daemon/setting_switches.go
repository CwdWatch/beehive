package daemon

import (
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

const QueueModeAll = "all"
const QueueModeOneAtATime = "one-at-a-time"

type ServiceTier string

const (
	TierAuto     ServiceTier = "auto"
	TierDefault  ServiceTier = "default"
	TierFlex     ServiceTier = "flex"
	TierScale    ServiceTier = "scale"
	TierPriority ServiceTier = "priority"
)

type Transport string

const (
	TransportSSE       Transport = "sse"
	TransportWebSocket Transport = "websocket"
)

// ServiceTierWireName returns the serde-compatible tier value.
func ServiceTierWireName(tier ServiceTier) string { return string(tier) }

// EffectiveServiceTier degrades unsupported explicit preferences to default; unset remains unset.
func EffectiveServiceTier(tier *ServiceTier, supports func(ServiceTier) bool) *ServiceTier {
	if tier == nil || *tier == TierDefault {
		return tier
	}
	if supports != nil && supports(*tier) {
		return tier
	}
	fallback := TierDefault
	return &fallback
}

// ValidateQueueMode enforces the two persisted follow-up queue modes.
func ValidateQueueMode(mode string) error {
	if mode != QueueModeAll && mode != QueueModeOneAtATime {
		return fmt.Errorf("invalid queue mode: %s", mode)
	}
	return nil
}

// HandleSetScopedModels validates and stores the live picker scope.
func (w *Worker) HandleSetScopedModels(payload json.RawMessage) DaemonResponse {
	const command = "set_scoped_models"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var input struct {
		ScopedModels []json.RawMessage `json:"scopedModels"`
	}
	if err := json.Unmarshal(payload, &input); err != nil {
		return responseFailure(nil, command, "set_scoped_models requires a scopedModels array", nil)
	}
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(payload, &raw)
	value, ok := raw["scopedModels"]
	if !ok || len(value) == 0 || value[0] != '[' {
		return responseFailure(nil, command, "set_scoped_models requires a scopedModels array", nil)
	}
	for _, entry := range input.ScopedModels {
		var v struct {
			Model         json.RawMessage `json:"model"`
			ThinkingLevel json.RawMessage `json:"thinkingLevel"`
		}
		if json.Unmarshal(entry, &v) != nil || len(v.Model) == 0 {
			return responseFailure(nil, command, "set_scoped_models requires scopedModels entries with a model", nil)
		}
		var model struct {
			Provider string `json:"provider"`
			ID       string `json:"id"`
		}
		if json.Unmarshal(v.Model, &model) != nil || model.Provider == "" || model.ID == "" {
			return responseFailure(nil, command, "set_scoped_models requires scopedModels entries with a model", nil)
		}
		if v.ThinkingLevel != nil {
			var level string
			if json.Unmarshal(v.ThinkingLevel, &level) != nil {
				return responseFailure(nil, command, "Invalid thinking level: expected one of off, minimal, low, medium, high, xhigh, max", nil)
			}
			if _, err := ParseThinkingLevel(level); err != nil {
				return responseFailure(nil, command, "Invalid thinking level: expected one of off, minimal, low, medium, high, xhigh, max", nil)
			}
		}
	}
	w.Mu.Lock()
	defer w.Mu.Unlock()
	w.Core.ScopedModels = append([]json.RawMessage(nil), input.ScopedModels...)
	return responseSuccess(nil, command, nil)
}

// HandleSetTransport persists the selected request transport.
func (w *Worker) HandleSetTransport(payload json.RawMessage) DaemonResponse {
	const command = "set_transport"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var req struct {
		Transport string `json:"transport"`
	}
	if json.Unmarshal(payload, &req) != nil {
		req.Transport = ""
	}
	setting := core.TransportAuto
	switch req.Transport {
	case "auto":
		setting = core.TransportAuto
	case "sse":
		setting = core.TransportSSE
	case "websocket", "websocket_cached", "websocket-cached":
		setting = core.TransportWebSocket
	default:
		return responseFailure(nil, command, "set_transport requires a transport", nil)
	}
	state := w.Snapshot()
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(state.CWD, w.Config.AgentDir))
	if err := settings.SetTransport(setting); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	return responseSuccess(nil, command, nil)
}

// HandleCycleThinkingLevel advances through levels supported by the active model.
func (w *Worker) HandleCycleThinkingLevel() DaemonResponse {
	const command = "cycle_thinking_level"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	e, ok := w.Engine.(*AgentSessionEngine)
	if !ok {
		return responseSuccess(nil, command, json.RawMessage("null"))
	}
	model, err := e.SessionModel()
	if err != nil || !model.Reasoning {
		return responseSuccess(nil, command, json.RawMessage("null"))
	}
	levels := e.SupportedThinkingLevels()
	if len(levels) == 0 {
		return responseSuccess(nil, command, json.RawMessage("null"))
	}
	current := e.EffectiveThinkingLevel()
	index := 0
	for i, level := range levels {
		if level == current {
			index = (i + 1) % len(levels)
			break
		}
	}
	req, _ := json.Marshal(map[string]string{"level": levels[index]})
	result := w.workerModelSwitch(e).SetThinkingLevel(req)
	if !result.Success {
		return responseFailure(nil, command, result.Error, result.ErrorInfo)
	}
	data, _ := json.Marshal(map[string]string{"level": levels[index]})
	return responseSuccess(nil, command, data)
}

// HandleSetServiceTier records the requested tier and applies the model-supported effective tier.
func (w *Worker) HandleSetServiceTier(payload json.RawMessage) DaemonResponse {
	const command = "set_service_tier"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var req struct {
		ServiceTier *types.ServiceTier `json:"serviceTier"`
	}
	if json.Unmarshal(payload, &req) != nil || req.ServiceTier == nil {
		return responseFailure(nil, command, "set_service_tier requires a serviceTier", nil)
	}
	switch *req.ServiceTier {
	case types.ServiceTierAuto, types.ServiceTierDefault, types.ServiceTierFlex, types.ServiceTierScale, types.ServiceTierPriority:
	default:
		return responseFailure(nil, command, "set_service_tier requires a serviceTier", nil)
	}
	e, _ := w.Engine.(*AgentSessionEngine)
	supported := *req.ServiceTier == types.ServiceTierDefault
	if e != nil && !supported {
		if model, err := e.SessionModel(); err == nil {
			supported = types.SupportsServiceTier(&model, *req.ServiceTier)
		}
	}
	effective := *req.ServiceTier
	if effective != types.ServiceTierDefault && !supported {
		effective = types.ServiceTierDefault
	}
	var cwd string
	preferenceChanged, effectiveChanged := false, false
	w.Mu.Lock()
	if w.Core != nil {
		preferenceChanged = w.Core.ServiceTier == nil || *w.Core.ServiceTier != string(*req.ServiceTier)
		effectiveChanged = w.Core.ActiveServiceTier == nil || *w.Core.ActiveServiceTier != string(effective)
		pref, active := string(*req.ServiceTier), string(effective)
		w.Core.ServiceTier = &pref
		w.Core.ActiveServiceTier = &active
		cwd = w.Core.CWD
		if preferenceChanged && w.Core.Store != nil {
			_, _ = w.Core.Store.PersistEntry("service_tier_change", sessionEntryFields(map[string]any{"serviceTier": req.ServiceTier}), NowISO())
		}
		if e != nil {
			e.ConfigureServiceTier(&effective)
		}
	}
	w.Mu.Unlock()
	if effectiveChanged {
		w.emitEngineWorkerEvent(map[string]any{"type": "service_tier_changed", "serviceTier": ServiceTierWireName(ServiceTier(effective))})
	}
	if preferenceChanged && supported {
		settings := core.NewSettingsManager(core.NewFileSettingsStorage(cwd, w.Config.AgentDir))
		_ = settings.SetDefaultServiceTierValue(*req.ServiceTier)
	}
	return responseSuccess(nil, command, nil)
}

// HandleCycleModel rotates through the current scope or authenticated model catalog.
func (w *Worker) HandleCycleModel(payload json.RawMessage) DaemonResponse {
	const command = "cycle_model"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	e, ok := w.Engine.(*AgentSessionEngine)
	if !ok {
		return responseFailure(nil, command, "This session does not support model switching", nil)
	}
	var req struct {
		Direction string `json:"direction"`
	}
	_ = json.Unmarshal(payload, &req)
	e.modelRegistryMu.RLock()
	registry := e.modelRegistry
	e.modelRegistryMu.RUnlock()
	if registry == nil {
		return responseSuccess(nil, command, json.RawMessage("null"))
	}
	current, currentErr := e.SessionModel()
	w.Mu.Lock()
	scoped := append([]json.RawMessage(nil), w.Core.ScopedModels...)
	w.Mu.Unlock()
	type scopedCandidate struct {
		model    types.Model
		thinking *string
	}
	candidates := registry.GetAvailable()
	selected := make([]scopedCandidate, 0, len(candidates))
	if len(scoped) > 0 {
		for _, raw := range scoped {
			var item struct {
				Model struct {
					Provider string `json:"provider"`
					ID       string `json:"id"`
				} `json:"model"`
				ThinkingLevel *string `json:"thinkingLevel"`
			}
			if json.Unmarshal(raw, &item) != nil {
				continue
			}
			for _, m := range candidates {
				if m.Provider == item.Model.Provider && m.ID == item.Model.ID {
					selected = append(selected, scopedCandidate{model: m, thinking: item.ThinkingLevel})
					break
				}
			}
		}
	} else {
		for _, model := range candidates {
			selected = append(selected, scopedCandidate{model: model})
		}
	}
	if len(selected) < 2 {
		return responseSuccess(nil, command, json.RawMessage("null"))
	}
	currentIndex := 0
	if currentErr == nil {
		for i, candidate := range selected {
			if candidate.model.Provider == current.Provider && candidate.model.ID == current.ID {
				currentIndex = i
				break
			}
		}
	}
	index := cycleModelIndex(currentIndex, len(selected), req.Direction)
	nextCandidate := selected[index]
	next := nextCandidate.model
	provider, id := next.Provider, next.ID
	body, _ := json.Marshal(map[string]string{"provider": provider, "modelId": id})
	result := w.workerModelSwitch(e).SetModel(body)
	if !result.Success {
		return responseFailure(nil, command, result.Error, result.ErrorInfo)
	}
	state := w.Snapshot()
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(state.CWD, w.Config.AgentDir))
	_ = settings.SetDefaultModelAndProvider(next.Provider, next.ID)
	var activeTier *types.ServiceTier
	if state.ServiceTier != nil {
		requested := types.ServiceTier(*state.ServiceTier)
		active := requested
		if requested != types.ServiceTierDefault && !types.SupportsServiceTier(&next, requested) {
			active = types.ServiceTierDefault
		}
		activeTier = &active
	}
	previousActive := state.ActiveServiceTier
	w.Mu.Lock()
	if w.Core != nil {
		w.Core.ActiveServiceTier = nil
		if activeTier != nil {
			activeValue := string(*activeTier)
			w.Core.ActiveServiceTier = &activeValue
		}
		e.ConfigureServiceTier(activeTier)
	}
	w.Mu.Unlock()
	changedTier := previousActive == nil && activeTier != nil || previousActive != nil && (activeTier == nil || *previousActive != string(*activeTier))
	if changedTier {
		wire := "auto"
		if activeTier != nil {
			wire = string(*activeTier)
		}
		w.emitEngineWorkerEvent(map[string]any{"type": "service_tier_changed", "serviceTier": wire})
	}
	if thinking := nextCandidate.thinking; thinking != nil {
		thinkingPayload, _ := json.Marshal(map[string]string{"level": *thinking})
		thinkingResult := w.workerModelSwitch(e).SetThinkingLevel(thinkingPayload)
		if !thinkingResult.Success {
			return responseFailure(nil, command, thinkingResult.Error, thinkingResult.ErrorInfo)
		}
	}
	w.PushRosterDelta()
	data, _ := json.Marshal(map[string]any{"model": next, "thinkingLevel": e.EffectiveThinkingLevel(), "serviceTier": func() string {
		if e.ServiceTier() == nil {
			return "auto"
		}
		return string(*e.ServiceTier())
	}(), "isScoped": len(scoped) > 0})
	return responseSuccess(nil, command, data)
}

func cycleModelIndex(current, count int, direction string) int {
	if direction == "backward" {
		return (current + count - 1) % count
	}
	return (current + 1) % count
}
