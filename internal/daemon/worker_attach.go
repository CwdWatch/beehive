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
	historyBefore any
	lastUser      any
}

// attachInputsCapture resolves model metadata before taking the worker lock,
// then captures summary and connection values against one stable selection.
func (w *Worker) attachInputsCapture(clientCaps []string) attachInputSnapshot {
	for {
		details := readConnectionModelDetails(w.Engine)
		w.Mu.Lock()
		if details.identity != workerModelIdentity(w.Engine) {
			w.Mu.Unlock()
			continue
		}
		var core SessionCore
		var messages []json.RawMessage
		var historyBefore, lastUser any
		if w.Core != nil {
			core = *w.Core
			messages = []json.RawMessage{}
			if core.Store != nil {
				messages = core.Store.Messages()
			}
			if core.Store != nil && WantsWindowed(clientCaps) {
				page := core.Store.TranscriptPage(TranscriptPage{From: "end", Limit: attachTailMessageBudget})
				messages = page.Messages
				if page.More {
					historyBefore = page.FirstEntryID
					lastUser = core.Store.LastUserPromptMS()
				}
			}
		}
		connection := details.capture(w.Engine, w.userBash)
		summary := summaryInputSnapshot{
			Core: core, Model: details.model, ThinkingLevel: connection.thinkingLevel,
			BashRunning: connection.isBashRunning,
		}
		if engine, ok := w.Engine.(*AgentSessionEngine); ok {
			summary.ModelFallbackMessage = engine.ModelFallbackMessage()
			summary.QuotaParked = engine.IsQuotaParked(time.Now())
			summary.SubagentsRunning = engine.HasRunningSubagents()
			summary.ProgressNote = engine.ProgressNote()
			summary.RetainedToolOutput = engine.RetainedToolOutput()
		}
		stable := details.identity == workerModelIdentity(w.Engine)
		w.Mu.Unlock()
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
		ClientID           string          `json:"clientId"`
		Capabilities       []string        `json:"capabilities"`
		ClientCapabilities []string        `json:"clientCapabilities"`
		ResumeCursor       json.RawMessage `json:"resumeCursor"`
		ConnectionToken    string          `json:"connectionToken"`
	}
	if json.Unmarshal(payload, &request) != nil {
		return responseFailure(nil, command, "invalid attach payload", nil)
	}
	clientID := request.ClientID
	if clientID == "" {
		clientID = "anonymous"
	}
	caps := AttachClientCapabilities(request.Capabilities, request.Capabilities != nil)
	clientCaps := caps
	if request.ClientCapabilities != nil {
		clientCaps = append([]string(nil), request.ClientCapabilities...)
	}
	retained := true
	if request.ConnectionToken != "" {
		retained = w.RetainSessionClients(request.ConnectionToken, []string{clientID})
	}
	w.Mu.Lock()
	if retained && w.Core != nil && !containsString(w.Core.AttachedClientIDs, clientID) {
		w.Core.AttachedClientIDs = append(w.Core.AttachedClientIDs, clientID)
	}
	w.Mu.Unlock()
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
	snap := map[string]any{"activeSessionId": core.ActiveSessionID, "summary": summary, "state": state, "messages": messages, "lastEventSequence": seq, "lastEventCursor": cursor, "children": []any{}}
	if historyBefore != nil {
		snap["historyBeforeEntryId"] = historyBefore
		if lastUser != nil {
			snap["lastUserPromptMs"] = lastUser
		}
	}
	result := map[string]any{"protocol": map[string]any{"name": "beehive.daemon", "version": 7}, "activeSessionId": core.ActiveSessionID, "snapshot": snap, "replay": replay, "lastEventSequence": seq, "lastEventCursor": cursor, "client": map[string]any{"id": clientID, "capabilities": clientCaps}}
	slim := containsString(caps, "slim_attach")
	if !slim {
		result["state"] = summary
		result["messages"] = messages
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
		if usage := SessionStats(core.Store, inputs.modelContextWindow)["contextUsage"]; usage != nil {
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
		ClientID        string `json:"clientId"`
		ConnectionToken string `json:"connectionToken"`
	}
	if json.Unmarshal(payload, &request) != nil {
		return responseFailure(nil, command, "invalid detach payload", nil)
	}
	if request.ClientID == "" {
		request.ClientID = "anonymous"
	}
	w.sideQuestions.AbortForClient(request.ClientID)
	w.inputPauses.ReleaseAllForOwner(request.ClientID)
	if request.ConnectionToken != "" {
		w.ReleaseSessionClients(request.ConnectionToken)
	}
	w.Mu.Lock()
	if w.Core != nil {
		stillHeld := false
		for _, ids := range w.attachments {
			if containsString(ids, request.ClientID) {
				stillHeld = true
				break
			}
		}
		if !stillHeld {
			w.Core.AttachedClientIDs = removeString(w.Core.AttachedClientIDs, request.ClientID)
		}
	}
	w.Mu.Unlock()
	select {
	case w.Work <- struct{}{}:
	default:
	}
	return responseSuccess(nil, command, nil)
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

func attachSessionSummaryWithInputs(w *Worker, core SessionCore, inputs summaryInputSnapshot) SessionSummary {
	count := 0
	sessionID := ""
	var sessionFile, sessionName *string
	var created, modified, lastActivityAt, firstMessage, parentSessionPath *string
	var usage, persistedModel json.RawMessage
	var anthropicWarning *bool
	if core.Store != nil {
		count, sessionID = core.Store.MessageCount(), core.Store.SessionID()
		sessionName = core.Store.SessionName()
		firstMessage = core.Store.FirstMessage()
		headerTimestamp := core.Store.Header.Timestamp
		if headerTimestamp != "" {
			created, modified = &headerTimestamp, &headerTimestamp
		}
		scalars := core.Store.ScanMessageScalars()
		if scalars.LastTimestampMS != nil {
			lastActivity := sessionISOFromUnixMilliseconds(*scalars.LastTimestampMS)
			lastActivityAt = &lastActivity
		}
		if core.Store.Path != "" {
			sessionFile = &core.Store.Path
			if info, ok := ReadSessionInfo(core.Store.Path); ok {
				if info.Created != "" {
					created = &info.Created
				}
				parentSessionPath = info.ParentSessionPath
				if info.Model != nil {
					persistedModel = rawJSON(map[string]string{"provider": info.Model[0], "id": info.Model[1]})
				}
				if info.Usage != nil {
					usage = rawJSON(info.Usage)
				}
			}
			if stat, err := os.Stat(core.Store.Path); err == nil {
				fileModified := stat.ModTime().UTC().Format("2006-01-02T15:04:05.000Z")
				modified = &fileModified
				if lastActivityAt == nil {
					lastActivityAt = &fileModified
				}
			}
		}
		if lastActivityAt == nil {
			lastActivityAt = modified
		}
		if usage == nil {
			entries := make([]SessionEntry, 0, len(core.Store.Entries))
			for _, row := range core.Store.Entries {
				fields := make(map[string]any, len(row.Fields))
				for key, value := range row.Fields {
					fields[key] = value
				}
				entries = append(entries, SessionEntry{Type: row.Type, ID: row.ID, Fields: fields})
			}
			if summary := ownUsageSummaryOf(entries); summary != nil {
				usage = rawJSON(summary)
			}
		}
		warning := core.Store.AnthropicWarningShown()
		anthropicWarning = &warning
	}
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
	if core.Store != nil {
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
		Usage: usage, WorkerState: &workerState, WorkerPid: &workerPID, WorkerInstanceID: workerInstanceID,
		Model: model, ModelFallbackMessage: fallback, RuntimeKind: &runtimeKind, UnfinishedActionCount: &unfinished,
		AnthropicWarningShown: anthropicWarning,
	}
}
