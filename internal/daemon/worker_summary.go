package daemon

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/types"
)

// HandleGetConnectionState assembles the session snapshot sent when a client attaches.
func (w *Worker) HandleGetConnectionState() DaemonResponse {
	const command = "get_connection_state"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	core, captured := w.connectionStateCapture()
	thinkingLevel := captured.thinkingLevel
	availableThinkingLevels := captured.availableThinkingLevels
	model := captured.model
	contextWindow := captured.modelContextWindow

	serviceTier := "auto"
	if core.ActiveServiceTier != nil {
		serviceTier = *core.ActiveServiceTier
	}
	state := AgentConnectionState{
		ActiveSessionID:         &core.ActiveSessionID,
		Cwd:                     core.CWD,
		Model:                   model,
		ThinkingLevel:           thinkingLevel,
		ServiceTier:             serviceTier,
		AvailableThinkingLevels: availableThinkingLevels,
		IsStreaming:             core.Busy,
		IsCompacting:            core.Compacting,
		IsBashRunning:           captured.isBashRunning,
		RetryAttempt:            0,
		SteeringMode:            core.SteeringMode,
		FollowUpMode:            core.FollowUpMode,
		AutoCompactionEnabled:   core.AutoCompactionEnabled,
		SessionActions:          sessionSnapshot(&core),
		Goal:                    captured.goal,
		ScopedModels:            append([]json.RawMessage{}, core.ScopedModels...),
		ActiveToolNames:         []string{},
	}
	if contextWindow != nil && core.Store != nil {
		if usage := SessionStats(core.Store, contextWindow)["contextUsage"]; usage != nil {
			state.ContextUsage = rawJSON(usage)
		}
	}
	if core.Store != nil {
		state.SessionID = core.Store.SessionID()
		state.SessionName = core.Store.SessionName()
		state.LeafID = core.Store.ActiveLeafID()
		state.MessageCount = uint32(core.Store.MessageCount())
		state.CompactionCount = uint32(core.Store.CompactionCount())
		state.Goal = rawJSON(GoalStateInSessionStore(core.Store))
		if core.Store.Path != "" {
			state.SessionFile = &core.Store.Path
			dir := filepath.Dir(core.Store.Path)
			state.SessionDir = &dir
		}
	}
	values := make(map[string]json.RawMessage)
	if err := json.Unmarshal(rawJSON(state), &values); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	return responseSuccess(nil, command, assembleConnectionState(ConnectionStateInputs{
		Values: values, Model: state.Model, ThinkingLevel: state.ThinkingLevel,
		AvailableThinkingLevels: state.AvailableThinkingLevels, IsBashRunning: state.IsBashRunning,
		Goal: state.Goal, ContextUsage: state.ContextUsage,
	}))
}

type capturedConnectionState struct {
	model                   json.RawMessage
	thinkingLevel           string
	availableThinkingLevels []string
	isBashRunning           bool
	goal                    json.RawMessage
	modelContextWindow      *uint64
}

func (w *Worker) connectionStateCapture() (SessionCore, capturedConnectionState) {
	for {
		identity := workerModelIdentity(w.Engine)
		details := readConnectionModelDetails(w.Engine)
		w.Mu.Lock()
		if w.Core == nil {
			w.Mu.Unlock()
			return SessionCore{}, details.capture(w.Engine, w.userBash)
		}
		core := *w.Core
		if identity != workerModelIdentity(w.Engine) {
			w.Mu.Unlock()
			continue
		}
		inputs := details.capture(w.Engine, w.userBash)
		if identity != workerModelIdentity(w.Engine) {
			w.Mu.Unlock()
			continue
		}
		w.Mu.Unlock()
		return core, inputs
	}
}

type connectionModelDetails struct {
	identity                [2]string
	model                   json.RawMessage
	availableThinkingLevels []string
	modelContextWindow      *uint64
}

func workerModelIdentity(engine SessionEngine) [2]string {
	if selectable, ok := engine.(interface{ CurrentSelection() EngineModelSelection }); ok {
		selection := selectable.CurrentSelection()
		var identity [2]string
		if selection.Provider != nil {
			identity[0] = *selection.Provider
		}
		if selection.Model != nil {
			identity[1] = *selection.Model
		}
		return identity
	}
	return [2]string{}
}

func readConnectionModelDetails(engine SessionEngine) connectionModelDetails {
	details := connectionModelDetails{}
	if selectable, ok := engine.(interface{ CurrentSelection() EngineModelSelection }); ok {
		selection := selectable.CurrentSelection()
		if selection.Provider != nil {
			details.identity[0] = *selection.Provider
		}
		if selection.Model != nil {
			details.identity[1] = *selection.Model
		}
	}
	if resolvedEngine, ok := engine.(interface {
		SessionModel() (types.Model, error)
		ModelContextWindow() *uint64
	}); ok {
		details.modelContextWindow = resolvedEngine.ModelContextWindow()
		if model, err := resolvedEngine.SessionModel(); err == nil {
			details.model = rawJSON(model)
			if model.Reasoning {
				details.availableThinkingLevels = make([]string, 0)
				for _, level := range types.GetSupportedThinkingLevels(&model) {
					details.availableThinkingLevels = append(details.availableThinkingLevels, level.WireName())
				}
			}
		}
	}
	if details.availableThinkingLevels == nil {
		details.availableThinkingLevels = []string{"off"}
	}
	return details
}

func (d connectionModelDetails) capture(engine SessionEngine, userBash *UserBash) capturedConnectionState {
	inputs := capturedConnectionState{model: d.model, thinkingLevel: "off", availableThinkingLevels: d.availableThinkingLevels, modelContextWindow: d.modelContextWindow, goal: json.RawMessage("null")}
	if thinker, ok := engine.(interface{ EffectiveThinkingLevel() string }); ok {
		if level := thinker.EffectiveThinkingLevel(); level != "" {
			inputs.thinkingLevel = level
		}
	}
	if bash := userBash; bash != nil {
		inputs.isBashRunning = bash.IsRunning()
	}
	if goal, ok := engine.(interface{ GoalStateValue() any }); ok {
		inputs.goal = rawJSON(goal.GoalStateValue())
	}
	return inputs
}

// emitActionUpdate broadcasts a queue projection only when it changes.
func (w *Worker) emitActionUpdate(snapshot *SessionActionSnapshot) {
	w.emitActionUpdateRaw(snapshot)
}

func (w *Worker) emitActionUpdateRaw(snapshot *SessionActionSnapshot) {
	w.Mu.Lock()
	defer w.Mu.Unlock()
	w.emitActionUpdateLocked(snapshot)
}

func (w *Worker) emitActionUpdateLocked(snapshot *SessionActionSnapshot) {
	if w.Core == nil || w.Events == nil {
		return
	}
	var previous SessionActionSnapshot
	if json.Unmarshal(w.Core.LastActionSnapshot, &previous) == nil && bytes.Equal(mustJSON(previous), mustJSON(*snapshot)) {
		return
	}
	w.Core.LastActionSnapshot = mustJSON(*snapshot)
	event, err := json.Marshal(map[string]any{"type": "session_action_update", "actions": snapshot})
	if err != nil {
		return
	}
	payload, err := w.Core.SessionEventPayload(event)
	if err == nil {
		w.Events.Send(SessionEventFrame(payload))
	}
}

func (w *Worker) emitActionUpdateFresh() {
	w.Mu.Lock()
	defer w.Mu.Unlock()
	if w.Core == nil {
		return
	}
	snapshot := sessionSnapshot(w.Core)
	w.emitActionUpdateLocked(&snapshot)
}

func mustJSON(value any) []byte {
	encoded, _ := json.Marshal(value)
	return encoded
}

// compactActionLabel collapses whitespace and limits an active queue label to 160 runes.
func compactActionLabel(text string) string {
	compact := strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(compact) <= 160 {
		return compact
	}
	runes := []rune(compact)
	return strings.TrimRight(string(runes[:157]), " ") + "..."
}

// summaryProjection contains the live values needed to derive summary status fields.
type summaryProjection struct {
	Busy, Compacting, HasQueued, HasRunningSubagents bool
	MessageCount                                     int
	RuntimeKind                                      string
}

// projectSummaryStatus mirrors the shared lifecycle/activity/active decision used by roster rows.
func projectSummaryStatus(p summaryProjection) (lifecycle, activity string, active bool) {
	streaming := p.Busy
	lifecycle = "draft"
	if p.RuntimeKind == "subagent" || p.MessageCount != 0 || streaming {
		lifecycle = "live"
	}
	if streaming || p.Compacting || p.HasRunningSubagents {
		activity = "working"
	} else {
		activity = "idle"
	}
	active = streaming || p.Compacting || p.HasQueued
	return
}

// sessionSnapshot projects the two queue lanes into their stable client-visible text form.
func sessionSnapshot(core *SessionCore) SessionActionSnapshot {
	lane := func(items []QueuedItem) []string {
		rows := make([]string, 0, len(items))
		for _, item := range items {
			if item.Preview != nil {
				rows = append(rows, *item.Preview)
			} else {
				rows = append(rows, item.Message)
			}
		}
		return rows
	}
	return SessionActionSnapshot{
		QueuedCount: uint32(len(core.Steering) + len(core.FollowUp)),
		Steering:    lane(core.Steering), FollowUps: lane(core.FollowUp),
	}
}
