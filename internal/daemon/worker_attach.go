package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

const attachTailMessageBudget = 512

type attachInputSnapshot struct {
	core          SessionCore
	summary       summaryInputSnapshot
	connection    capturedConnectionState
	messages      []json.RawMessage
	historyBefore *string
	lastUser      *uint64
}

// attachInputsCapture resolves model metadata before taking the worker lock,
// then captures summary and connection values against one stable selection.
func (w *Worker) attachInputsCapture(clientCaps []string) attachInputSnapshot {
	for {
		details := readConnectionModelDetails(w.Engine)
		w.lockCore()
		if details.identity != workerModelIdentity(w.Engine) {
			w.unlockCore()
			continue
		}
		var core SessionCore
		var messages []json.RawMessage
		var historyBefore *string
		var lastUser *uint64
		if w.Core != nil {
			core = *w.Core
			core.Steering = make([]QueuedItem, len(w.Core.Steering))
			for i, item := range w.Core.Steering {
				core.Steering[i] = cloneQueuedItem(item)
			}
			core.FollowUp = make([]QueuedItem, len(w.Core.FollowUp))
			for i, item := range w.Core.FollowUp {
				core.FollowUp[i] = cloneQueuedItem(item)
			}
			messages = []json.RawMessage{}
			if core.Store != nil && WantsWindowed(clientCaps) {
				page := core.Store.TranscriptPage(TranscriptPage{From: "end", Limit: attachTailMessageBudget})
				messages = page.Messages
				if page.More && page.FirstEntryID != nil {
					historyBefore = page.FirstEntryID
					lastUser = core.Store.LastUserPromptMS()
				}
			} else if core.Store != nil {
				messages = core.Store.Messages()
				if messages == nil {
					messages = []json.RawMessage{}
				}
			}
		}
		connection := details.capture(w.Engine, w.userBash)
		summary := summaryInputSnapshot{
			Core: core, Model: details.model, ThinkingLevel: connection.thinkingLevel,
			BashRunning: connection.isBashRunning,
		}
		if core.Store != nil {
			captureSessionSummaryInputs(&summary, core.Store)
		}
		if engine, ok := w.Engine.(*AgentSessionEngine); ok {
			summary.ModelFallbackMessage = engine.ModelFallbackMessage()
			summary.QuotaParked = engine.IsQuotaParked(time.Now())
			summary.SubagentsRunning = engine.HasRunningSubagents()
			summary.ProgressNote = engine.ProgressNote()
			summary.RetainedToolOutput = engine.RetainedToolOutput()
		}
		stable := details.identity == workerModelIdentity(w.Engine)
		w.unlockCore()
		if stable {
			return attachInputSnapshot{
				core: core, summary: summary, connection: connection,
				messages: messages, historyBefore: historyBefore, lastUser: lastUser,
			}
		}
	}
}

// HandleAttach builds the connection snapshot. payload is the raw attach command body.
func (w *Worker) HandleAttach(payload json.RawMessage) DaemonResponse {
	const command = "attach"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var request struct {
		ClientID           json.RawMessage `json:"clientId"`
		Capabilities       json.RawMessage `json:"capabilities"`
		ClientCapabilities json.RawMessage `json:"clientCapabilities"`
		ResumeCursor       json.RawMessage `json:"resumeCursor"`
		ConnectionToken    json.RawMessage `json:"connectionToken"`
	}
	if json.Unmarshal(payload, &request) != nil {
		return responseFailure(nil, command, "invalid attach payload", nil)
	}
	clientID := "anonymous"
	if requestedClientID := attachString(request.ClientID); requestedClientID != nil {
		clientID = *requestedClientID
	}
	decodeCaps := func(raw json.RawMessage) ([]string, bool) {
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil || items == nil {
			return nil, false
		}
		caps := make([]string, 0, len(items))
		for _, item := range items {
			var value *string
			if json.Unmarshal(item, &value) == nil && value != nil {
				caps = append(caps, *value)
			}
		}
		return caps, true
	}
	requestedCaps, present := decodeCaps(request.Capabilities)
	caps := AttachClientCapabilities(requestedCaps, present)
	clientCaps := caps
	if echoed, present := decodeCaps(request.ClientCapabilities); present {
		clientCaps = echoed
	}
	if token := attachString(request.ConnectionToken); token != nil {
		w.RetainSessionClients(*token, []string{clientID})
	} else {
		w.lockCore()
		if w.Core != nil && !containsString(w.Core.AttachedClientIDs, clientID) {
			w.Core.AttachedClientIDs = append(w.Core.AttachedClientIDs, clientID)
		}
		w.unlockCore()
	}
	captured := w.attachInputsCapture(clientCaps)
	core := captured.core
	messages := captured.messages
	historyBefore, lastUser := captured.historyBefore, captured.lastUser
	summary := attachSessionSummaryWithInputs(w, core, captured.summary)
	if core.Store != nil {
		if engine, ok := w.Engine.(*AgentSessionEngine); ok {
			engine.modelRegistryMu.RLock()
			registry := engine.modelRegistry
			engine.modelRegistryMu.RUnlock()
			sessionID := core.Store.SessionID()
			w.contextTree.PokeRefresh(context.Background(), &sessionID, core.Store.Path, func(ctx context.Context, id, file string) (*CachedContextTreeWalk, error) {
				return walkContextTreeChildren(w.Config.AgentDir, id, nil, file, registry)
			})
		}
	}
	if WantsImageElision(clientCaps) {
		ElideSnapshotImagePayloads(messages)
	}
	state := attachConnectionState(captured)
	seq := core.LastEventSequence
	cursor := map[string]any{"generation": core.Generation, "sequence": seq}
	var resume *types.DaemonResumeCursor
	if len(request.ResumeCursor) > 0 && string(request.ResumeCursor) != "null" {
		var parsed types.DaemonResumeCursor
		if json.Unmarshal(request.ResumeCursor, &parsed) == nil {
			resume = &parsed
		}
	}
	replay := CreateDaemonReplayInfo(resume, seq, core.Generation)
	snap := struct {
		ActiveSessionID string            `json:"activeSessionId"`
		Summary         SessionSummary    `json:"summary"`
		State           any               `json:"state"`
		Messages        []json.RawMessage `json:"messages"`
		LastSequence    uint64            `json:"lastEventSequence"`
		LastCursor      any               `json:"lastEventCursor"`
		Children        []any             `json:"children"`
		HistoryBefore   *string           `json:"historyBeforeEntryId,omitempty"`
		LastUser        *uint64           `json:"lastUserPromptMs,omitempty"`
	}{core.ActiveSessionID, summary, state, messages, seq, cursor, []any{}, historyBefore, lastUser}
	result := struct {
		Protocol        any                `json:"protocol"`
		ActiveSessionID string             `json:"activeSessionId"`
		State           *SessionSummary    `json:"state,omitempty"`
		Messages        *[]json.RawMessage `json:"messages,omitempty"`
		Snapshot        any                `json:"snapshot"`
		Replay          any                `json:"replay"`
		LastSequence    uint64             `json:"lastEventSequence"`
		LastCursor      any                `json:"lastEventCursor"`
		Client          any                `json:"client"`
	}{Protocol: map[string]any{"name": "beehive.daemon", "version": 7}, ActiveSessionID: core.ActiveSessionID,
		Snapshot: snap, Replay: replay, LastSequence: seq, LastCursor: cursor,
		Client: struct {
			ID           string   `json:"id"`
			Capabilities []string `json:"capabilities"`
		}{clientID, clientCaps},
	}
	if !containsString(caps, "slim_attach") {
		result.State = &summary
		result.Messages = &messages
	}
	return responseSuccess(nil, command, result)
}

func attachConnectionState(captured attachInputSnapshot) any {
	core, inputs := captured.core, captured.connection
	serviceTier := "auto"
	if core.ActiveServiceTier != nil {
		serviceTier = *core.ActiveServiceTier
	}
	state := AgentConnectionState{
		ActiveSessionID: &core.ActiveSessionID, Cwd: core.CWD, Model: inputs.model,
		ThinkingLevel: inputs.thinkingLevel, ServiceTier: serviceTier,
		AvailableThinkingLevels: inputs.availableThinkingLevels,
		IsStreaming:             core.Busy, IsCompacting: core.Compacting,
		IsBashRunning: inputs.isBashRunning, RetryAttempt: 0,
		SteeringMode: core.SteeringMode, FollowUpMode: core.FollowUpMode,
		AutoCompactionEnabled: core.AutoCompactionEnabled,
		SessionActions:        sessionSnapshot(&core), Goal: inputs.goal,
		ScopedModels: append([]json.RawMessage{}, core.ScopedModels...), ActiveToolNames: []string{},
	}
	if inputs.modelContextWindow != nil && core.Store != nil {
		if usage := StoreContextUsage(core.Store, inputs.modelContextWindow); usage != nil {
			state.ContextUsage = rawJSON(contextUsageWire(usage))
		}
	}
	if core.Store != nil {
		state.SessionID = core.Store.SessionID()
		state.SessionName = core.Store.SessionName()
		state.LeafID = core.Store.ActiveLeafID()
		state.MessageCount = uint32(core.Store.MessageCount())
		state.CompactionCount = uint32(core.Store.CompactionCount())
		if core.Store.Path != "" {
			state.SessionFile = &core.Store.Path
			dir := filepath.Dir(core.Store.Path)
			state.SessionDir = &dir
		}
	}
	values := make(map[string]json.RawMessage)
	if encoded, err := json.Marshal(state); err == nil {
		_ = json.Unmarshal(encoded, &values)
	}
	return assembleConnectionState(ConnectionStateInputs{
		Values: values, Model: state.Model, ThinkingLevel: state.ThinkingLevel,
		AvailableThinkingLevels: state.AvailableThinkingLevels, IsBashRunning: state.IsBashRunning,
		Goal: state.Goal, ContextUsage: state.ContextUsage,
	})
}

// HandleDetach releases one client's connection-scoped retention and pause leases.
func (w *Worker) HandleDetach(payload json.RawMessage) DaemonResponse {
	const command = "detach"
	var request struct {
		ClientID        json.RawMessage `json:"clientId"`
		ConnectionToken json.RawMessage `json:"connectionToken"`
	}
	if json.Unmarshal(payload, &request) != nil {
		return responseFailure(nil, command, "invalid detach payload", nil)
	}
	clientID := "anonymous"
	if id := attachString(request.ClientID); id != nil {
		clientID = *id
	}
	w.sideQuestions.AbortForClient(clientID)
	w.inputPauses.ReleaseAllForOwner(clientID)
	if token := attachString(request.ConnectionToken); token != nil {
		w.ReleaseSessionClients(*token)
	}
	w.lockCore()
	if w.Core != nil {
		stillHeld := false
		for _, ids := range w.attachments {
			if containsString(ids, clientID) {
				stillHeld = true
				break
			}
		}
		if !stillHeld {
			w.Core.AttachedClientIDs = removeString(w.Core.AttachedClientIDs, clientID)
		}
	}
	w.unlockCore()
	select {
	case w.Work <- struct{}{}:
	default:
	}
	return responseSuccess(nil, command, nil)
}

func attachString(raw json.RawMessage) *string {
	var value *string
	if json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return value
}

func containsString(rows []string, value string) bool {
	for _, row := range rows {
		if row == value {
			return true
		}
	}
	return false
}
func removeString(rows []string, value string) []string {
	out := rows[:0]
	for _, row := range rows {
		if row != value {
			out = append(out, row)
		}
	}
	return out
}

func attachSessionSummary(w *Worker, core SessionCore) SessionSummary {
	for {
		details := readConnectionModelDetails(w.Engine)
		connection := details.capture(w.Engine, w.userBash)
		inputs := summaryInputSnapshot{Core: core, Model: details.model, ThinkingLevel: connection.thinkingLevel, BashRunning: connection.isBashRunning}
		if core.Store != nil {
			captureSessionSummaryInputs(&inputs, core.Store)
		}
		if engine, ok := w.Engine.(*AgentSessionEngine); ok {
			inputs.ModelFallbackMessage = engine.ModelFallbackMessage()
			inputs.QuotaParked = engine.IsQuotaParked(time.Now())
			inputs.SubagentsRunning = engine.HasRunningSubagents()
			inputs.ProgressNote = engine.ProgressNote()
			inputs.RetainedToolOutput = engine.RetainedToolOutput()
		}
		if details.identity == workerModelIdentity(w.Engine) {
			return attachSessionSummaryWithInputs(w, core, inputs)
		}
	}
}

func captureSessionSummaryInputs(inputs *summaryInputSnapshot, store *SessionFile) {
	if inputs == nil || store == nil {
		return
	}
	if published := store.publishedSnapshot(); published != nil {
		capturePublishedSessionSummaryInputs(inputs, published)
		return
	}
	stored := &inputs.StoreSummary
	stored.MessageCount = store.MessageCount()
	stored.SessionID = store.SessionID()
	if name := store.SessionName(); name != nil {
		value := *name
		inputs.SessionName = &value
	}
	if first := store.FirstMessage(); first != nil {
		value := *first
		inputs.FirstMessage = &value
	}
	headerTimestamp := store.Header.Timestamp
	stored.Created = &headerTimestamp
	if store.Header.ParentSession != nil {
		parent := *store.Header.ParentSession
		stored.ParentSessionPath = &parent
	}
	path := store.Path
	stored.SessionFile = &path
	if timestamp := store.ScanMessageScalars().LastTimestampMS; timestamp != nil {
		lastActivity := sessionISOFromUnixMilliseconds(*timestamp)
		stored.LastActivityAt = &lastActivity
	}
	if store.Path != "" {
		if info, ok := ReadSessionInfo(path); ok {
			if info.Model != nil {
				stored.PersistedModel = rawJSON(map[string]string{"provider": info.Model[0], "id": info.Model[1]})
			}
			if info.Usage != nil {
				stored.Usage = rawJSON(info.Usage)
			}
		}
		if stat, err := os.Stat(path); err == nil {
			modified := stat.ModTime().UTC().Format("2006-01-02T15:04:05.000Z")
			stored.Modified = &modified
			if stored.LastActivityAt == nil {
				stored.LastActivityAt = &modified
			}
		}
	}
	if stored.LastActivityAt == nil {
		stored.LastActivityAt = stored.Modified
		if stored.LastActivityAt == nil {
			stored.LastActivityAt = &headerTimestamp
		}
	}
	if store.Path == "" {
		if published := store.publishedSnapshot(); published != nil {
			if published.OwnUsage != nil {
				stored.Usage = rawJSON(published.OwnUsage)
			}
		} else {
			entries := make([]SessionEntry, 0, len(store.Entries))
			for _, row := range store.Entries {
				fields := make(map[string]any, len(row.Fields))
				for key, value := range row.Fields {
					fields[key] = value
				}
				entries = append(entries, SessionEntry{Type: row.Type, ID: row.ID, Fields: fields})
			}
			if summary := ownUsageSummaryOf(entries); summary != nil {
				stored.Usage = rawJSON(summary)
			}
		}
	}
	warning := store.AnthropicWarningShown()
	stored.AnthropicWarning = &warning
}

// capturePublishedSessionSummaryInputs combines independent immutable store facts
// with on-disk sidecars. It does not access the live SessionFile.
func capturePublishedSessionSummaryInputs(inputs *summaryInputSnapshot, published *sessionFileSnapshot) {
	if inputs == nil || published == nil {
		return
	}
	stored := &inputs.StoreSummary
	stored.MessageCount, stored.SessionID = published.MessageCount, published.SessionID
	if published.HasName {
		value := published.Name
		inputs.SessionName = &value
	}
	if published.HasFirstMessage {
		value := published.FirstMessage
		inputs.FirstMessage = &value
	}
	created := published.Created
	stored.Created = &created
	if published.HasParentPath {
		value := published.ParentPath
		stored.ParentSessionPath = &value
	}
	path := published.Path
	stored.SessionFile = &path
	if published.HasLastActivity {
		value := sessionISOFromUnixMilliseconds(published.LastActivityMS)
		stored.LastActivityAt = &value
	}
	if path != "" {
		if info, ok := ReadSessionInfo(path); ok {
			if info.Model != nil {
				stored.PersistedModel = rawJSON(map[string]string{"provider": info.Model[0], "id": info.Model[1]})
			}
			if info.Usage != nil {
				stored.Usage = rawJSON(info.Usage)
			}
		}
		if stat, err := os.Stat(path); err == nil {
			modified := stat.ModTime().UTC().Format("2006-01-02T15:04:05.000Z")
			stored.Modified = &modified
			if stored.LastActivityAt == nil {
				stored.LastActivityAt = &modified
			}
		}
	}
	if stored.LastActivityAt == nil {
		stored.LastActivityAt = stored.Modified
		if stored.LastActivityAt == nil {
			stored.LastActivityAt = &created
		}
	}
	if path == "" && published.OwnUsage != nil {
		stored.Usage = rawJSON(published.OwnUsage)
	}
	warning := published.AnthropicWarning
	stored.AnthropicWarning = &warning
}

func attachSessionSummaryWithInputs(w *Worker, core SessionCore, inputs summaryInputSnapshot) SessionSummary {
	count := 0
	sessionID := ""
	var sessionFile, sessionName *string
	var created, modified, lastActivityAt, firstMessage, parentSessionPath *string
	var usage, persistedModel json.RawMessage
	var anthropicWarning *bool
	stored := inputs.StoreSummary
	count, sessionID = stored.MessageCount, stored.SessionID
	sessionName = inputs.SessionName
	created, modified, lastActivityAt, firstMessage = stored.Created, stored.Modified, stored.LastActivityAt, inputs.FirstMessage
	parentSessionPath = stored.ParentSessionPath
	usage, persistedModel, anthropicWarning = stored.Usage, stored.PersistedModel, stored.AnthropicWarning
	sessionFile = stored.SessionFile
	model := inputs.Model
	if model == nil {
		model = persistedModel
	}
	thinking := inputs.ThinkingLevel
	if thinking == "" {
		thinking = "default"
	}
	fallback, progress := inputs.ModelFallbackMessage, inputs.ProgressNote
	quotaParked, subagentsRunning := inputs.QuotaParked, inputs.SubagentsRunning
	messageCount := uint32(count)
	lifecycle := activeLifecycle(core.RuntimeKind, count == 0, core.Busy)
	activity := "idle"
	if core.Busy || core.Compacting || subagentsRunning {
		activity = "working"
	}
	active := core.Busy || core.Compacting || len(core.Steering)+len(core.FollowUp) > 0
	activeSessionID, runtimeKind := core.ActiveSessionID, core.RuntimeKind
	rlfDepth := core.RLMDepth
	toolCount := core.ToolUseCount
	toolCountPtr := (*uint64)(nil)
	if toolCount > 0 {
		toolCountPtr = &toolCount
	}
	workerPID, workerState, unfinished, registeredCron := uint32(os.Getpid()), "ready", uint32(0), false
	bashRunning := inputs.BashRunning
	var contextHealth *ContextHealthSnapshot
	if core.Store != nil || inputs.StorePresent {
		activeMS, accruingAsOf := core.CompactionClock()
		health := &ContextHealthSnapshot{ActiveMsSinceCompaction: activeMS, AccruingAsOfMs: accruingAsOf, CompactionEpoch: core.CompactionEpochID()}
		if retained := inputs.RetainedToolOutput; retained != nil {
			health.ToolOutputTokens, health.ToolResultsSinceRelease = &retained.Tokens, &retained.ResultsSinceRelease
			health.LastReleaseKind = retained.LastRelease
		}
		contextHealth = health
	}
	var workerInstanceID *string
	if w.Config.WorkerInstanceID != "" {
		workerInstanceID = &w.Config.WorkerInstanceID
	}
	sequence := w.rosterDeltaSequence.Load()
	rosterDeltaSequence := &sequence
	return SessionSummary{
		ID: core.ActiveSessionID, Lifecycle: lifecycle, Activity: activity, IsSessionActive: active,
		HasRegisteredCronJob: &registeredCron, RlmDepth: &rlfDepth, ActiveSessionID: &activeSessionID,
		SessionID: sessionID, SessionFile: sessionFile, SessionName: sessionName, Cwd: core.CWD,
		ThinkingLevel: &thinking, IsStreaming: core.Busy, IsCompacting: core.Compacting,
		IsQuotaParked: &quotaParked, IsBashRunning: &bashRunning, IsRunningTools: core.Busy && len(core.RunningToolCalls) > 0,
		HasRunningSubagents: subagentsRunning, AttachedClients: uint32(len(core.AttachedClientIDs)), MessageCount: messageCount,
		SessionActions: sessionSnapshot(&core), Created: created, Modified: modified, LastActivityAt: lastActivityAt, FirstMessage: firstMessage,
		ProgressNote: progress, ToolUseCount: toolCountPtr, ContextHealth: contextHealth, ParentSessionPath: parentSessionPath,
		ParentActiveSessionID: core.ParentActiveSessionID, ParentSessionID: core.ParentSessionID, RlmChildID: core.RLMChildID,
		Usage: usage, WorkerState: &workerState, WorkerPid: &workerPID, RosterDeltaSequence: rosterDeltaSequence, WorkerInstanceID: workerInstanceID,
		Model: model, ModelFallbackMessage: fallback, RuntimeKind: &runtimeKind, UnfinishedActionCount: &unfinished,
		AnthropicWarningShown: anthropicWarning,
	}
}
