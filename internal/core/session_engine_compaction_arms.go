package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/types"
)

const maxCompactionAttempts = 3

type CompactionOutcomeReason string
type CompactionOutcomeKind string

const (
	CompactionOutcomeThreshold CompactionOutcomeReason = "threshold"
	CompactionOutcomeOverflow  CompactionOutcomeReason = "overflow"
	CompactionOutcomeRequested CompactionOutcomeReason = "requested"
	CompactionOutcomeSkipped   CompactionOutcomeKind   = "skipped"
	CompactionOutcomeFailed    CompactionOutcomeKind   = "failed"
	CompactionOutcomeCancelled CompactionOutcomeKind   = "cancelled"
)

func (s *AgentSession) RefinementSignal() agent.AbortSignal {
	s.refinementCancelMu.Lock()
	defer s.refinementCancelMu.Unlock()
	if s.RefinementCancel == nil {
		return agent.AbortSignal{}
	}
	return s.RefinementCancel.Signal()
}

func (s *AgentSession) LatestCompactionTimestamp() (uint64, bool) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if s.Session == nil {
		return 0, false
	}
	var latest uint64
	found := false
	for _, entry := range s.Session.currentEntries() {
		if entry.Type != "compaction" {
			continue
		}
		ms, ok := timestampMillis(entry.Timestamp)
		if ok && (!found || ms > latest) {
			latest, found = ms, true
		}
	}
	return latest, found
}
func timestampMillis(raw string) (uint64, bool) {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return 0, false
	}
	if t.UnixMilli() < 0 {
		return 0, false
	}
	return uint64(t.UnixMilli()), true
}

func (s *AgentSession) AutoCompactionDue(model types.Model) bool {
	if s.Agent == nil {
		return false
	}
	state := s.Agent.State()
	messages := make([]SessionAgentMessage, 0, len(state.Messages))
	for _, message := range state.Messages {
		if row, ok := LoopMessageToSession(message); ok {
			messages = append(messages, row)
		}
	}
	return s.CheckAutoCompaction(messages, model, state.ThinkingLevel)
}

// liveContextTokens offers only context from successful turns after the newest compaction.
func liveContextTokens(messages []AgentMessage) (uint64, bool) {
	estimate := EstimateContextTokens(messages)
	var compactionAt uint64
	hasCompaction := false
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].RoleName() == "compactionSummary" {
			compactionAt, hasCompaction = uint64(messages[i].Timestamp), true
			break
		}
	}
	if estimate.LastUsageIndex != nil {
		anchor := messages[*estimate.LastUsageIndex]
		if hasCompaction && uint64(anchor.Assistant.Timestamp) <= compactionAt {
			return 0, false
		}
		return estimate.Tokens, true
	}
	var last *agent.AgentMessage
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Assistant != nil {
			last = &messages[i]
			break
		}
	}
	if last == nil || last.Assistant.StopReason == agent.StopReasonError || last.Assistant.StopReason == agent.StopReasonAborted {
		return 0, false
	}
	if hasCompaction && uint64(last.Assistant.Timestamp) <= compactionAt {
		return 0, false
	}
	return estimate.Tokens, true
}

func (s *AgentSession) CheckAutoCompaction(messages []SessionAgentMessage, model types.Model, thinking agent.ThinkingLevel) bool {
	settings := s.CompactionSettings()
	if !settings.Enabled || model.ContextWindow == 0 || s.Plugins == nil {
		return false
	}
	loop := RebuiltLoopMessages(messages)
	contextTokens, ok := liveContextTokens(loop)
	if !ok {
		return false
	}
	maxOut := ai.EffectiveRequestMaxTokens(&model, ModelThinkingLevel(thinking))
	facts := map[string]any{"context_tokens": contextTokens, "context_window": model.ContextWindow, "max_output_tokens": maxOut, "reserve_tokens": settings.ReserveTokens, "keep_recent_tokens": settings.KeepRecentTokens}
	modelFacts := ModelFacts{Provider: model.Provider, ID: model.ID, ContextWindow: model.ContextWindow, MaxTokens: model.MaxTokens}
	return len(s.Plugins.Run("auto_compaction", modelFacts, facts)) > 0
}

func (s *AgentSession) DropTrailingAssistant(filter TrailingAssistantFilter) {
	if s.Agent == nil {
		return
	}
	state := s.Agent.State()
	if len(state.Messages) == 0 {
		return
	}
	last := state.Messages[len(state.Messages)-1]
	if last.Assistant == nil {
		return
	}
	if filter == TrailingAssistantErrorOnly && last.Assistant.StopReason != agent.StopReasonError {
		return
	}
	state.Messages = state.Messages[:len(state.Messages)-1]
	s.Agent.SetMessages(state.Messages)
}
func (s *AgentSession) DropFailedGoalContinuation() {
	if s.Agent == nil {
		return
	}
	s.Agent.MutateMessages(func(messages *[]agent.AgentMessage) {
		rows := *messages
		corpse := -1
		for i := len(rows) - 1; i >= 0; i-- {
			switch rows[i].RoleName() {
			case "custom", "bashExecution", "branchSummary", "compactionSummary":
				continue
			default:
				corpse = i
			}
			break
		}
		if corpse < 0 || rows[corpse].Assistant == nil {
			return
		}
		a := rows[corpse].Assistant
		noProgress := a.StopReason == agent.StopReasonError || TurnProducedNoOutput(a)
		if !noProgress {
			return
		}
		contextIndex := -1
		for i := corpse - 1; i >= 0; i-- {
			if rows[i].RoleName() != "custom" {
				break
			}
			p := rows[i].Payload
			ct, _ := p["customType"].(string)
			details, _ := p["details"].(map[string]any)
			kind, _ := details["kind"].(string)
			if ct == "goal_context" && kind == "continuation" {
				contextIndex = i
				break
			}
		}
		if contextIndex < 0 {
			return
		}
		result := append(rows[:corpse], rows[corpse+1:]...)
		result = append(result[:contextIndex], result[contextIndex+1:]...)
		*messages = result
	})
}

// LastTurnActivity distinguishes a single REPL check on an automatic retry
// from a new request, a completion notice, or sustained tool work.
func (s *AgentSession) LastTurnActivity() TurnActivity {
	if s.Agent == nil {
		return TurnUsedTools
	}
	activity := TurnWithoutTools
	messages := s.Agent.State().Messages
	for i := len(messages) - 1; i >= 0; i-- {
		row := messages[i]
		switch row.RoleName() {
		case "user":
			if activity == TurnUsedTools && row.User != nil && loopUserText(row.User.Content) == GoalBackoffWakeMarkerText {
				return TurnAutomaticCheck
			}
			return activity
		case "custom":
			switch row.Payload["customType"] {
			case types.InboxNoticeCustomType, HEARTBEAT_PROMPT_CUSTOM_TYPE:
				return activity
			case GoalContextCustomType:
				details, _ := row.Payload["details"].(map[string]any)
				if activity == TurnUsedTools && details["kind"] == string(GoalContextContinuation) {
					return TurnAutomaticCheck
				}
				return activity
			}
		case "assistant":
			if row.Assistant == nil {
				continue
			}
			for _, part := range row.Assistant.Content {
				if part.Type != "toolCall" && part.ToolCall == nil {
					continue
				}
				if activity == TurnUsedTools || part.ToolCall == nil || part.ToolCall.Name != "python_repl" {
					return TurnUsedTools
				}
				activity = TurnUsedTools
			}
		}
	}
	return activity
}

func (s *AgentSession) LastAssistantMessage() *SessionAgentMessage {
	if s.Agent == nil {
		return nil
	}
	messages := s.Agent.State().Messages
	for i := len(messages) - 1; i >= 0; i-- {
		row, ok := LoopMessageToSession(messages[i])
		if ok && row.Standard != nil && row.Standard.RoleName() == "assistant" {
			return &row
		}
	}
	return nil
}

// Compact summarizes and persists the pre-cut history, then rebuilds the live context.
func (s *AgentSession) Compact(customInstructions *string, model types.Model, apiKey *string, abort *agent.AbortSignal) (CompactOutcome, error) {
	CompactionTrace("compact.enter", map[string]any{"customInstructions": customInstructions != nil})
	started := time.Now()
	var summaryDelta SummaryDeltaSink
	s.compactionSummaryMu.Lock()
	if s.CompactionSummarySink != nil {
		summaryDelta = *s.CompactionSummarySink
	}
	s.compactionSummaryMu.Unlock()
	var remote *RemoteCompactionInputs
	remoteEnabled := true
	if s.AuxiliaryModel != nil {
		remoteEnabled = NewSettingsManager(NewFileSettingsStorage(s.AuxiliaryModel.Cwd, s.AuxiliaryModel.AgentDir)).GetCompactionRemote()
	}
	if remoteEnabled && ai.SupportsRemoteCompaction(&model) && s.Agent != nil {
		state := s.Agent.State()
		tools := make([]types.Tool, 0, len(state.Tools))
		for _, tool := range state.Tools {
			params, _ := json.Marshal(tool.Parameters())
			tools = append(tools, types.Tool{Name: tool.Name(), Description: tool.Description(), Parameters: params})
		}
		remote = &RemoteCompactionInputs{SystemPrompt: state.SystemPrompt, Tools: tools}
	}
	options := CompactOptions{Model: model, APIKey: apiKey, CustomInstructions: customInstructions, Settings: s.CompactionSettings(), Abort: abort, Auxiliary: s.AuxiliaryModel, SummaryDelta: summaryDelta, SemanticEdges: s.SemanticEdges, Remote: remote}
	if s.CompactionFlight != nil {
		s.CompactionFlight.Lock()
		defer s.CompactionFlight.Unlock()
	}
	outcome, err := s.compactionAttempts(options, started)
	if err != nil {
		return CompactOutcome{}, err
	}
	if outcome.Run == nil {
		CompactionTrace("compact.skipped", nil)
		return outcome, nil
	}
	if s.Session == nil {
		return CompactOutcome{}, errors.New("session is unavailable")
	}
	s.sessionMu.Lock()
	rebuilt := RebuiltContextAfterCompaction(s.Session)
	s.sessionMu.Unlock()
	if s.Agent != nil {
		s.Agent.SetMessages(rebuilt)
	}
	CompactionTrace("compact.rebuilt_context", map[string]any{"messages": len(rebuilt)})
	if s.KernelState != nil && s.Agent != nil {
		s.sessionMu.Lock()
		state, syncErr := SyncAfterCompaction(s.KernelState, s.Session, s.Agent)
		s.sessionMu.Unlock()
		if syncErr != nil {
			return CompactOutcome{}, syncErr
		}
		outcome.Run.IPythonState = state
	}
	CompactionTrace("compact.returned", map[string]any{"notice": outcome.Run.IPythonState != nil})
	return outcome, nil
}
func (s *AgentSession) recordSummaryUsage(usage *ModelUsage) {
	if usage == nil || s.Session == nil {
		return
	}
	if s.UsageStore != nil {
		if err := s.UsageStore.AppendModelUsage(context.Background(), s.Session.GetSessionID(), *usage); err != nil {
			log.Printf("bh-core: model usage row not persisted: %v", err)
		}
		return
	}
	row, _ := json.Marshal(usage)
	_, _ = s.Session.AppendCustomEntryRetained(ModelUsageCustomType, row)
}

func (s *AgentSession) RecordCompactionOutcome(reason CompactionOutcomeReason, outcome CompactionOutcomeKind, content string) (types.CustomMessage, error) {
	flight := s.CompactionFlight
	if flight != nil {
		flight.Lock()
		defer flight.Unlock()
	}
	row := CreateCompactionOutcomeMessage(content, reason, outcome)
	if s.Session != nil {
		if _, err := s.Session.AppendCustomMessageRetained(row.CustomType, row.Content, row.Display, row.Details); err != nil {
			log.Printf("bh-core: compaction outcome row not persisted: %v", err)
		}
	}
	if s.Agent != nil {
		if loop, ok := SessionMessageToLoop(SessionAgentMessage{Custom: row}); ok {
			state := s.Agent.State()
			state.Messages = append(state.Messages, loop)
			s.Agent.SetMessages(state.Messages)
		}
	}
	return row, nil
}
func (s *AgentSession) RebuildBranchContext(entries []types.FileEntry) error {
	if s.Session == nil {
		return errors.New("session is unavailable")
	}
	s.sessionMu.Lock()
	s.Session.AdoptEntries(entries)
	rebuilt := RebuiltContextAfterCompaction(s.Session)
	s.sessionMu.Unlock()
	if s.Agent != nil {
		s.Agent.SetMessages(rebuilt)
	}
	return nil
}

func (s *AgentSession) compactionAttempts(options CompactOptions, started time.Time) (CompactOutcome, error) {
	for i := 0; i < maxCompactionAttempts; i++ {
		s.sessionMu.Lock()
		if s.Session == nil {
			s.sessionMu.Unlock()
			return CompactOutcome{}, errors.New("session is unavailable")
		}
		attempt, err := PrepareAttempt(s.Session, options)
		s.sessionMu.Unlock()
		if err != nil {
			var skip CompactSkip
			if errors.As(err, &skip) {
				return CompactionSkipped(skip.UserMessage()), nil
			}
			return CompactOutcome{}, err
		}
		if !s.AutoRefineAllowed {
			attempt.History = WithoutRefinements(attempt.History)
			attempt.TurnPrefixMessages = WithoutRefinements(attempt.TurnPrefixMessages)
		}
		attemptOptions := options
		if s.AutoRefineAllowed {
			attemptOptions.HarnessDigest = s.harnessDigestInputs()
		}
		prepared, committed, err := func() (PreparedCompaction, bool, error) {
			bill := &SummaryBill{}
			defer func() { s.recordSummaryUsage(bill.Take()) }()
			prepared, err := SummarizeAttempt(attempt, attemptOptions, bill)
			if err != nil {
				return PreparedCompaction{}, false, err
			}
			if !s.AutoRefineAllowed {
				prepared.Entry.HarnessDigest = nil
				prepared.Entry.HarnessStateFingerprint = nil
			}
			s.sessionMu.Lock()
			committed, commitErr := CommitAttempt(s.Session, &attempt, prepared, options.Abort)
			s.sessionMu.Unlock()
			if commitErr != nil {
				return PreparedCompaction{}, false, commitErr
			}
			if committed {
				bill.Take()
			}
			return prepared, committed, nil
		}()
		if err != nil {
			return CompactOutcome{}, err
		}
		if committed {
			return CompactionRan(CompactRun{Result: prepared.Result, Entry: prepared.Entry, DurationMS: uint64(time.Since(started).Milliseconds())}), nil
		}
		if options.Abort != nil {
			if err = agent.ThrowIfAbortedSignal(options.Abort); err != nil {
				return CompactOutcome{}, err
			}
		}
	}
	return CompactOutcome{}, fmt.Errorf("compaction retried %d times while the branch kept changing; try again", maxCompactionAttempts)
}

type refinementTaskResult struct {
	Value CommittedRefinement
	Err   error
}

// startRefinement runs an ephemeral refinement without reserving a user turn.
func (s *AgentSession) startRefinement(options RefineOptions, source RefinementSource, model types.Model, apiKey *string) <-chan refinementTaskResult {
	result := make(chan refinementTaskResult, 1)
	session, loop, flight, inFlight := s.Session, s.Agent, s.CompactionFlight, s.RefinementsInFlight
	cancel, agentDir, auxiliary, usageStore := s.RefinementSignal(), s.AgentDir, s.AuxiliaryModel, s.UsageStore
	stores, err := s.RefinementStores()
	if err != nil {
		result <- refinementTaskResult{Err: err}
		close(result)
		return result
	}
	go func() {
		defer close(result)
		if session == nil || loop == nil {
			result <- refinementTaskResult{Err: errors.New("session is unavailable")}
			return
		}
		sessionID := session.GetSessionID()
		refiner, err := SessionRefinerCallWithContext(cancel.Context(), auxiliary, model, apiKey, sessionID)
		if err != nil {
			result <- refinementTaskResult{Err: err}
			return
		}
		refiner = RecordedRefinerCall(refiner, "refine", session, usageStore)
		committed, err := RunRefinement(session, loop, flight, inFlight, cancel, agentDir, options, source, model, refiner, stores)
		result <- refinementTaskResult{Value: committed, Err: err}
	}()
	return result
}

func (s *AgentSession) harnessDigestInputs() *HarnessDigestInputs {
	if !s.HarnessRefinementsEnabled() || s.HarnessDigest == nil || s.Agent == nil {
		return nil
	}
	var texts []string
	for _, message := range s.Agent.State().Messages {
		switch message.RoleName() {
		case "user":
			if text := UserText(message.Content); text != "" {
				texts = append(texts, text)
			}
		case "assistant":
			if message.Assistant == nil {
				continue
			}
			var parts []string
			for _, block := range message.Assistant.Content {
				if block.Text != nil && block.Text.Text != "" {
					parts = append(parts, block.Text.Text)
				}
			}
			if text := strings.Join(parts, " "); text != "" {
				texts = append(texts, text)
			}
		}
	}
	var objective *string
	if s.Session != nil {
		s.sessionMu.Lock()
		objective = LoadPersistedGoalDriver(s.Session).State().Objective
		s.sessionMu.Unlock()
	}
	context := *s.HarnessDigest
	return &HarnessDigestInputs{Context: context, Terms: DigestQueryTerms(objective, recentMessageTextsNewestFirst(texts))}
}
