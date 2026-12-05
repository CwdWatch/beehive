package daemon

import (
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/types"
)

// HandleGetConnectionState assembles the session snapshot sent when a client attaches.
func (w *Worker) HandleGetConnectionState() DaemonResponse {
	const command = "get_connection_state"
	if w == nil || w.Core == nil {
		return responseFailure(nil, command, "Session is not available", nil)
	}
	core := w.Snapshot()
	if !core.Created {
		return responseFailure(nil, command, "Session is not available", nil)
	}

	thinkingLevel := "off"
	availableThinkingLevels := []string{"off"}
	var model json.RawMessage
	var contextWindow *uint64
	if engine, ok := w.Engine.(interface {
		SessionModel() (types.Model, error)
		CurrentSelection() EngineModelSelection
		ModelContextWindow() *uint64
	}); ok {
		selection := engine.CurrentSelection()
		if selection.Thinking != nil && *selection.Thinking != "" {
			thinkingLevel = *selection.Thinking
		}
		contextWindow = engine.ModelContextWindow()
		if resolved, err := engine.SessionModel(); err == nil {
			model = rawJSON(resolved)
			if resolved.Reasoning {
				availableThinkingLevels = make([]string, 0, len(resolved.ThinkingLevelMap))
				for level := range resolved.ThinkingLevelMap {
					availableThinkingLevels = append(availableThinkingLevels, string(level))
				}
				sort.Strings(availableThinkingLevels)
			}
		}
	}

	serviceTier := "auto"
	if core.ActiveServiceTier != nil {
		serviceTier = *core.ActiveServiceTier
	} else if core.ServiceTier != nil {
		serviceTier = *core.ServiceTier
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
		IsBashRunning:           w.userBash != nil && w.userBash.IsRunning(),
		RetryAttempt:            0,
		SteeringMode:            core.SteeringMode,
		FollowUpMode:            core.FollowUpMode,
		AutoCompactionEnabled:   core.AutoCompactionEnabled,
		SessionActions:          sessionSnapshot(&core),
		Goal:                    json.RawMessage("null"),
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
