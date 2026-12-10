package daemon

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/core"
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
		SessionActions:          captured.sessionActions,
		Goal:                    captured.goal,
		ScopedModels:            append([]json.RawMessage{}, core.ScopedModels...),
		ActiveToolNames:         []string{},
	}
	if contextWindow != nil && core.Store != nil {
		var usage map[string]any
		if published := core.Store.publishedSnapshot(); published != nil {
			usage = published.contextUsage(contextWindow)
		} else {
			usage = StoreContextUsage(core.Store, contextWindow)
		}
		if usage != nil {
			state.ContextUsage = rawJSON(contextUsageWire(usage))
		}
	}
	if core.Store != nil {
		state.SessionID = core.Store.SessionID()
		state.SessionName = core.Store.SessionName()
		state.LeafID = core.Store.ActiveLeafID()
		state.MessageCount = uint32(core.Store.MessageCount())
		state.CompactionCount = uint32(core.Store.CompactionCount())
		// The live engine's goal wins; the worker's store copy only covers a session not built yet.
		if live, ok := w.Engine.(interface{ CurrentGoalState() *types.GoalState }); !ok || live.CurrentGoalState() == nil {
			state.Goal = rawJSON(GoalStateInSessionStore(core.Store))
		}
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
	return responseSuccess(nil, command, directConnectionState(ConnectionStateInputs{
		Values: values, Model: state.Model, ThinkingLevel: state.ThinkingLevel,
		AvailableThinkingLevels: state.AvailableThinkingLevels, IsBashRunning: state.IsBashRunning,
		Goal: state.Goal, ContextUsage: state.ContextUsage,
	}))
}

type capturedConnectionState struct {
	sessionActions          SessionActionSnapshot
	model                   json.RawMessage
	thinkingLevel           string
	availableThinkingLevels []string
	isBashRunning           bool
	goal                    json.RawMessage
	modelContextWindow      *uint64
}

// summaryInputSnapshot carries session-store metadata and live engine values
// captured while the worker core lock is held and the selected model is stable.
type sessionSummaryStoreInputs struct {
	MessageCount      int
	SessionID         string
	SessionFile       *string
	Created           *string
	Modified          *string
	LastActivityAt    *string
	ParentSessionPath *string
	Usage             json.RawMessage
	PersistedModel    json.RawMessage
	AnthropicWarning  *bool
}

type summaryInputSnapshot struct {
	Core                 SessionCore
	StorePresent         bool
	SessionName          *string
	FirstMessage         *string
	StoreSummary         sessionSummaryStoreInputs
	ThinkingLevel        string
	Model                json.RawMessage
	ModelFallbackMessage *string
	BashRunning          bool
	QuotaParked          bool
	SubagentsRunning     bool
	ProgressNote         *string
	RetainedToolOutput   *core.ToolOutputStats
}

// summaryInputsAndSnapshot mirrors Rust's SummaryInputs::lock: registry-backed
// model details are resolved before the core lock, then checked against the
// live selection both before and after engine values are captured.
func (w *Worker) summaryInputsAndSnapshot() summaryInputSnapshot {
	for {
		details := readConnectionModelDetails(w.Engine)
		w.lockCore()
		if details.identity != workerModelIdentity(w.Engine) {
			w.unlockCore()
			continue
		}
		var snapshot summaryInputSnapshot
		var publishedStore *sessionFileSnapshot
		if w.Core != nil {
			snapshot.Core = cloneSessionCore(w.Core)
			if store := w.Core.Store; store != nil {
				snapshot.StorePresent = true
				publishedStore = store.publishedSnapshot()
				if publishedStore == nil {
					captureSessionSummaryInputs(&snapshot, store)
				}
			}
			snapshot.Core.Store = nil
		}
		w.unlockCore()
		if publishedStore != nil {
			capturePublishedSessionSummaryInputs(&snapshot, publishedStore)
		}
		snapshot.Model = details.model
		snapshot.ThinkingLevel = "default"
		if thinker, ok := w.Engine.(interface{ EffectiveThinkingLevel() string }); ok {
			if level := thinker.EffectiveThinkingLevel(); level != "" {
				snapshot.ThinkingLevel = level
			}
		}
		if w.userBash != nil {
			snapshot.BashRunning = w.userBash.IsRunning()
		}
		if engine, ok := w.Engine.(*AgentSessionEngine); ok {
			snapshot.ModelFallbackMessage = engine.ModelFallbackMessage()
			snapshot.QuotaParked = engine.IsQuotaParked(time.Now())
			snapshot.SubagentsRunning = engine.HasRunningSubagents()
			snapshot.ProgressNote = engine.ProgressNote()
			snapshot.RetainedToolOutput = engine.RetainedToolOutput()
		}
		stable := details.identity == workerModelIdentity(w.Engine)
		if stable {
			return snapshot
		}
	}
}

func (w *Worker) connectionStateCapture() (SessionCore, capturedConnectionState) {
	for {
		// Resolve registry-backed details before the core lock. Validate that
		// they still describe the selected model after taking the lock and
		// again after capturing the engine's live values.
		details := readConnectionModelDetails(w.Engine)
		w.lockCore()
		if details.identity != workerModelIdentity(w.Engine) {
			w.unlockCore()
			continue
		}
		if w.Core == nil {
			inputs := details.capture(w.Engine, w.userBash)
			stable := details.identity == workerModelIdentity(w.Engine)
			w.unlockCore()
			if stable {
				return SessionCore{}, inputs
			}
			continue
		}
		core := *w.Core
		inputs := details.capture(w.Engine, w.userBash)
		inputs.sessionActions = w.coreSnapshot().sessionActions()
		stable := details.identity == workerModelIdentity(w.Engine)
		w.unlockCore()
		if stable {
			return core, inputs
		}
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
	var published bool
	if agent, ok := engine.(*AgentSessionEngine); ok {
		if facts := agent.publishedServingModel.Load(); facts != nil && facts.identity == details.identity {
			details.model = append(json.RawMessage(nil), facts.model...)
			details.availableThinkingLevels = make([]string, len(facts.levels))
			copy(details.availableThinkingLevels, facts.levels)
			published = true
		}
	}
	if resolvedEngine, ok := engine.(interface {
		SessionModel() (types.Model, error)
		ModelContextWindow() *uint64
	}); ok {
		details.modelContextWindow = resolvedEngine.ModelContextWindow()
		if !published {
			if model, err := resolvedEngine.SessionModel(); err == nil {
				details.model, details.availableThinkingLevels = servingModelWire(model)
			}
		}
	}
	if details.availableThinkingLevels == nil {
		details.availableThinkingLevels = []string{"off"}
	}
	return details
}

func (d connectionModelDetails) capture(engine SessionEngine, userBash *UserBash) capturedConnectionState {
	inputs := capturedConnectionState{model: d.model, thinkingLevel: "default", availableThinkingLevels: d.availableThinkingLevels, modelContextWindow: d.modelContextWindow, goal: json.RawMessage("null")}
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
	w.lockCore()
	defer w.unlockCore()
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
	w.lockCore()
	defer w.unlockCore()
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
	indices := func(items []QueuedItem, classify func(QueuedItem) bool) []int {
		var result []int
		for index, item := range items {
			if classify(item) {
				result = append(result, index)
			}
		}
		return result
	}
	var active *SessionActionActive
	if len(core.ActiveAction) > 0 {
		_ = json.Unmarshal(core.ActiveAction, &active)
	}
	return SessionActionSnapshot{
		QueuedCount: uint32(len(core.steeringItems()) + len(core.followUpItems())),
		Steering:    lane(core.steeringItems()),
		FollowUps:   lane(core.followUpItems()),
		RlmChildStatus: QueueLaneIndices{
			Steering: indices(core.steeringItems(), func(item QueuedItem) bool { return IsReservedChildStatusJSON(item.CustomMessage) }),
			FollowUp: indices(core.followUpItems(), func(item QueuedItem) bool { return IsReservedChildStatusJSON(item.CustomMessage) }),
		},
		InjectedPrompts: QueueLaneIndices{
			Steering: indices(core.steeringItems(), isInjectedPromptItem),
			FollowUp: indices(core.followUpItems(), isInjectedPromptItem),
		},
		InboxNotice: QueueLaneIndices{
			Steering: indices(core.steeringItems(), isInboxNoticeItem),
			FollowUp: indices(core.followUpItems(), isInboxNoticeItem),
		},
		Active: active,
	}
}
