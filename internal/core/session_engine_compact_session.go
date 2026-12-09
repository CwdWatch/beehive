package core

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

// CompactOptions controls a session compaction request.
type CompactOptions struct {
	Model              types.Model
	APIKey             *string
	CustomInstructions *string
	Settings           CompactionRuntimeSettings
	Abort              *agent.AbortSignal
	HarnessDigest      *HarnessDigestInputs
	Auxiliary          *AuxiliaryModelContext
	SummaryDelta       SummaryDeltaSink
	SemanticEdges      *SemanticEdgeRecorder
	Remote             *RemoteCompactionInputs
}

// CompactRun holds the durable entry and model-visible outcome of compaction.
type CompactRun struct {
	Result       CompactionResult
	Entry        types.CompactionEntry
	DurationMS   uint64
	IPythonState *types.CustomMessage
}

// CompactOutcome reports whether compaction ran or was skipped.
type CompactOutcome struct {
	Run     *CompactRun
	Skipped string
}

func CompactionRan(run CompactRun) CompactOutcome    { return CompactOutcome{Run: &run} }
func CompactionSkipped(reason string) CompactOutcome { return CompactOutcome{Skipped: reason} }

// CompactionAttempt is the immutable snapshot summarized outside the session lock.
type CompactionAttempt struct {
	SessionID          string
	PrefixLeaf         *string
	Cut                CutPointResult
	PreviousSummary    *string
	PreviousCompaction *types.CompactionEntry
	RecentStateAnchor  *string
	History            []AgentMessage
	TurnPrefixMessages []AgentMessage
	TokensBefore       uint64
	Details            CompactionDetails
	FirstKeptEntry     string
	SemanticCompaction *SemanticCompaction
}

// PreparedCompaction is the summary and durable row awaiting commit.
type PreparedCompaction struct {
	Result CompactionResult
	Entry  types.CompactionEntry
}

const (
	shorterSummaryInstruction = "Your previous summary was cut off at the output limit. Write a shorter summary that fits: keep every required section and compress the detail."
	summaryTruncatedMarker    = "[summary truncated: earlier detail may be missing]"
	noPriorHistory            = "No prior history."
)

// SummaryBill records summary-call spend even when the compaction does not commit.
type SummaryBill struct {
	mu    sync.Mutex
	usage *ModelUsage
}

func (bill *SummaryBill) Add(model types.Model, usage *types.Usage) {
	if usage == nil {
		return
	}
	bill.mu.Lock()
	defer bill.mu.Unlock()
	accounting := ModelTokenUsage{InputTokens: usage.Input, OutputTokens: usage.Output, CacheRead: usage.CacheRead, CacheWrite: usage.CacheWrite, TotalTokens: usage.TotalTokens, Cost: usage.Cost}
	if bill.usage == nil {
		bill.usage = NewModelUsage("compaction_discarded", model.Provider, model.ID, accounting)
		return
	}
	bill.usage.Usage.InputTokens = saturatingAdd(bill.usage.Usage.InputTokens, accounting.InputTokens)
	bill.usage.Usage.OutputTokens = saturatingAdd(bill.usage.Usage.OutputTokens, accounting.OutputTokens)
	bill.usage.Usage.CacheRead = saturatingAdd(bill.usage.Usage.CacheRead, accounting.CacheRead)
	bill.usage.Usage.CacheWrite = saturatingAdd(bill.usage.Usage.CacheWrite, accounting.CacheWrite)
	bill.usage.Usage.TotalTokens = saturatingAdd(bill.usage.Usage.TotalTokens, accounting.TotalTokens)
	bill.usage.Usage.Cost.Input += accounting.Cost.Input
	bill.usage.Usage.Cost.Output += accounting.Cost.Output
	bill.usage.Usage.Cost.CacheRead += accounting.Cost.CacheRead
	bill.usage.Usage.Cost.CacheWrite += accounting.Cost.CacheWrite
	bill.usage.Usage.Cost.Total += accounting.Cost.Total
}

func (bill *SummaryBill) Take() *ModelUsage {
	bill.mu.Lock()
	defer bill.mu.Unlock()
	usage := bill.usage
	bill.usage = nil
	return usage
}

// SummaryCallWithRetry performs one summary request and retries once when the output was capped.
func SummaryCallWithRetry(compaction *SemanticCompaction, bill *SummaryBill, model types.Model, sessionID string, apiKey *string, headers map[string]string, maxTokens uint64, request []AgentMessage, onDelta SummaryDeltaSink, abort *agent.AbortSignal, failure string) (SummarySlice, error) {
	complete := func(request []AgentMessage, onDelta SummaryDeltaSink) (SummarySlice, error) {
		callHeaders := make(map[string]string, len(headers)+2)
		for key, value := range headers {
			callHeaders[key] = value
		}
		requestID := ""
		if compaction != nil {
			requestID = compaction.StartSlice(sessionID)
			if requestID != "" {
				callHeaders["X-ACP-Model-Request-ID"] = requestID
				callHeaders["Idempotency-Key"] = requestID
			}
		}
		slice, err := CompleteSummaryCall(&model, sessionID, apiKey, callHeaders, maxTokens, request, onDelta, abort, failure)
		if compaction != nil && requestID != "" {
			if err != nil {
				compaction.SliceFailed(requestID)
			} else {
				compaction.SliceResolved(requestID)
			}
		}
		return slice, err
	}
	first, err := complete(request, onDelta)
	if err != nil {
		return SummarySlice{}, err
	}
	if bill != nil {
		bill.Add(model, first.Usage)
	}
	if !first.Truncated {
		return first, nil
	}
	request = append([]AgentMessage(nil), request...)
	if len(request) > 0 && request[0].User != nil {
		user := *request[0].User
		request[0].User = &user
		switch content := request[0].User.Content.(type) {
		case string:
			request[0].User.Content = content + "\n\n" + shorterSummaryInstruction
		case []any:
			blocks := append([]any(nil), content...)
			request[0].User.Content = append(blocks, map[string]any{"type": "text", "text": shorterSummaryInstruction})
		}
	}
	retry, err := complete(request, nil)
	if err != nil {
		return SummarySlice{}, err
	}
	if bill != nil {
		bill.Add(model, retry.Usage)
	}
	usage := types.Usage{}
	if first.Usage != nil {
		usage = *first.Usage
	}
	if retry.Usage != nil {
		addUsage(&usage, *retry.Usage)
	}
	summary := retry.Summary
	if retry.Truncated {
		summary = summaryTruncatedMarker + "\n\n" + summary
	}
	return SummarySlice{Summary: summary, Usage: &usage, Truncated: retry.Truncated}, nil
}

// PrepareAttempt resolves the cut and snapshots the messages that the summarizer needs.
func PrepareAttempt(session *SessionManager, options CompactOptions) (CompactionAttempt, error) {
	entries := session.RetainedEntries()
	prep, err := PrepareCompaction(entries, options.Settings.KeepRecentTokens)
	if err != nil {
		return CompactionAttempt{}, err
	}
	historyEnd := prep.Cut.FirstKeptEntryIndex
	if prep.Cut.IsSplitTurn && prep.Cut.TurnStartIndex != nil {
		historyEnd = *prep.Cut.TurnStartIndex
	}
	project := func(start, end int) []AgentMessage {
		out := make([]AgentMessage, 0, end-start)
		for i := start; i < end; i++ {
			if message := messageFromEntry(entries[i]); message != nil {
				out = append(out, message.Loop)
			}
		}
		return out
	}
	firstKept := ""
	if prep.Cut.FirstKeptEntryIndex >= 0 && prep.Cut.FirstKeptEntryIndex < len(entries) {
		firstKept = entries[prep.Cut.FirstKeptEntryIndex].ID
	}
	context := BuildSessionContext(entries, session.GetLeafID())
	var leaf *string
	if value := session.GetLeafID(); value != nil {
		copy := *value
		leaf = &copy
	}
	history := project(prep.BoundaryStart, historyEnd)
	turnPrefix := project(historyEnd, prep.Cut.FirstKeptEntryIndex)
	ops := FileOperations{}
	ops.ensure()
	if prep.PreviousCompaction != nil && (prep.PreviousCompaction.FromHook == nil || !*prep.PreviousCompaction.FromHook) {
		var prior CompactionDetails
		if len(prep.PreviousCompaction.Details) > 0 && json.Unmarshal(prep.PreviousCompaction.Details, &prior) == nil {
			for _, path := range prior.ReadFiles {
				ops.Read[path] = struct{}{}
			}
			for _, path := range prior.ModifiedFiles {
				ops.Edited[path] = struct{}{}
			}
		}
	}
	for _, message := range append(history, turnPrefix...) {
		raw, marshalErr := json.Marshal(message)
		if marshalErr == nil {
			ExtractFileOpsFromMessage(types.AgentMessage{Raw: raw}, &ops)
		}
	}
	readFiles, modifiedFiles := ComputeFileLists(ops)
	semantic := options.SemanticEdges.BeginCompaction()
	return CompactionAttempt{SessionID: session.GetSessionID(), PrefixLeaf: leaf, Cut: prep.Cut, PreviousSummary: prep.PreviousSummary, PreviousCompaction: prep.PreviousCompaction, RecentStateAnchor: prep.RecentStateAnchor, History: history, TurnPrefixMessages: turnPrefix, TokensBefore: estimateSessionContextTokens(context.Messages).Tokens, Details: CompactionDetails{ReadFiles: readFiles, ModifiedFiles: modifiedFiles}, FirstKeptEntry: firstKept, SemanticCompaction: semantic}, nil
}

// SummarizeAttempt resolves the history and optional split-turn summaries without holding the session lock.
func SummarizeAttempt(attempt CompactionAttempt, options CompactOptions, bill *SummaryBill) (prepared PreparedCompaction, returnErr error) {
	completed := false
	defer func() {
		if attempt.SemanticCompaction != nil && !completed {
			if options.Abort != nil && options.Abort.IsAborted() {
				attempt.SemanticCompaction.Cancel()
			} else {
				attempt.SemanticCompaction.Fail()
			}
		}
	}()
	if err := agent.ThrowIfAbortedSignal(options.Abort); err != nil {
		return PreparedCompaction{}, err
	}
	remote := AttemptRemote(attempt, options, bill)
	if err := agent.ThrowIfAbortedSignal(options.Abort); err != nil {
		return PreparedCompaction{}, err
	}
	var remoteRow *types.RemoteCompaction
	if remote != nil {
		remoteRow = &remote.Remote
		if remote.Summary != nil {
			if options.SummaryDelta != nil {
				options.SummaryDelta(remote.Summary.Summary)
			}
			prepared = FinishAttempt(attempt, options, *remote.Summary, nil, remoteRow)
			completed = true
			return prepared, nil
		}
	}
	model, apiKey, headers := options.Model, options.APIKey, map[string]string(nil)
	if options.Auxiliary != nil {
		required := EstimateSummaryRequestTokens(attempt.History, attempt.TurnPrefixMessages, attempt.Cut.IsSplitTurn, attempt.PreviousSummary, attempt.RecentStateAnchor, options.CustomInstructions, options.Settings.ReserveTokens)
		routed := ResolveAuxiliaryModel(*options.Auxiliary, "compaction summary", options.Model, options.APIKey, &required)
		model, apiKey, headers = routed.Model, routed.APIKey, routed.Headers
	}
	historyMax := HistorySummaryCompletionBudget(options.Settings.ReserveTokens)
	turnMax := TurnPrefixSummaryCompletionBudget(options.Settings.ReserveTokens)
	type callResult struct {
		slice SummarySlice
		err   error
	}
	var turnPrefix *SummarySlice
	var turnCh chan callResult
	if attempt.Cut.IsSplitTurn && len(attempt.TurnPrefixMessages) > 0 {
		turnCh = make(chan callResult, 1)
		go func() {
			request := BuildTurnPrefixRequest(attempt.TurnPrefixMessages)
			slice, err := SummaryCallWithRetry(attempt.SemanticCompaction, bill, model, attempt.SessionID, apiKey, headers, turnMax, request, nil, options.Abort, "Turn prefix summarization failed")
			turnCh <- callResult{slice, err}
		}()
	}
	var history SummarySlice
	var err error
	if attempt.Cut.IsSplitTurn && len(attempt.TurnPrefixMessages) > 0 && len(attempt.History) == 0 {
		history.Summary = noPriorHistory
		if options.SummaryDelta != nil {
			options.SummaryDelta(noPriorHistory)
		}
	} else {
		request := BuildSummarizationRequest(attempt.History, options.CustomInstructions, attempt.PreviousSummary, attempt.RecentStateAnchor)
		history, err = SummaryCallWithRetry(attempt.SemanticCompaction, bill, model, attempt.SessionID, apiKey, headers, historyMax, request, options.SummaryDelta, options.Abort, "Summarization failed")
	}
	if turnCh != nil {
		var aborted <-chan struct{}
		if options.Abort != nil {
			aborted = options.Abort.Aborted()
		}
		select {
		case result := <-turnCh:
			if err == nil && result.err != nil {
				err = result.err
			}
			turnPrefix = &result.slice
		case <-aborted:
			return PreparedCompaction{}, agent.AbortedErrorValue()
		}
	}
	if err != nil {
		if abortErr := agent.ThrowIfAbortedSignal(options.Abort); abortErr != nil {
			return PreparedCompaction{}, abortErr
		}
		originalError := err
		messages := append(append([]AgentMessage(nil), attempt.History...), attempt.TurnPrefixMessages...)
		if len(messages) > 1 {
			mid := len(messages) / 2
			previous := attempt.PreviousSummary
			var slicedUsage types.Usage
			for _, slice := range [][]AgentMessage{messages[:mid], messages[mid:]} {
				request := BuildSummarizationRequest(slice, options.CustomInstructions, previous, attempt.RecentStateAnchor)
				history, err = SummaryCallWithRetry(attempt.SemanticCompaction, bill, model, attempt.SessionID, apiKey, headers, historyMax, request, nil, options.Abort, "Sliced summarization failed")
				if err != nil {
					break
				}
				if history.Usage != nil {
					addUsage(&slicedUsage, *history.Usage)
				}
				previous = &history.Summary
			}
			if err == nil {
				history.Usage = &slicedUsage
			}
		}
		if abortErr := agent.ThrowIfAbortedSignal(options.Abort); abortErr != nil {
			return PreparedCompaction{}, abortErr
		}
		if err != nil {
			var fallback strings.Builder
			fallback.WriteString("[Compaction summary request failed: " + originalError.Error() + ". The following is a truncated copy of the prior conversation, not a model-generated summary. Full history remains in the session transcript.]\n\n")
			if attempt.PreviousSummary != nil {
				fallback.WriteString("[Previous summary]: " + *attempt.PreviousSummary + "\n\n")
			}
			fallback.WriteString(SerializeSummaryConversation(messages))
			history = SummarySlice{Summary: truncateForSummary(fallback.String(), 48000)}
		} else {
			history.Summary = "[Initial compaction summary request failed: " + originalError.Error() + "; recovered using smaller slices.]\n\n" + history.Summary
		}
		turnPrefix = nil
		if options.SummaryDelta != nil {
			options.SummaryDelta(history.Summary)
		}
	}
	if err := agent.ThrowIfAbortedSignal(options.Abort); err != nil {
		return PreparedCompaction{}, err
	}
	if options.SummaryDelta != nil {
		remainder := ""
		if turnPrefix != nil {
			remainder = SplitSummary("", turnPrefix.Summary)
		}
		remainder += FileOpsBlock(attempt.Details.ReadFiles, attempt.Details.ModifiedFiles)
		if remainder != "" {
			options.SummaryDelta(remainder)
		}
	}
	prepared = FinishAttempt(attempt, options, history, turnPrefix, remoteRow)
	completed = true
	return prepared, nil
}

// FinishAttempt assembles the summary, usage, and persisted compaction row.
func FinishAttempt(attempt CompactionAttempt, options CompactOptions, history SummarySlice, turnPrefix *SummarySlice, remote *types.RemoteCompaction) PreparedCompaction {
	summary := history.Summary
	slices := []SummarySlice{history}
	if turnPrefix != nil {
		summary = SplitSummary(history.Summary, turnPrefix.Summary)
		slices = append(slices, *turnPrefix)
	}
	summary += FileOpsBlock(attempt.Details.ReadFiles, attempt.Details.ModifiedFiles)
	result := CompactionResult{Summary: summary, FirstKeptEntryID: attempt.FirstKeptEntry, TokensBefore: attempt.TokensBefore}
	for _, slice := range slices {
		if slice.Usage == nil {
			continue
		}
		if result.Usage == nil {
			copy := *slice.Usage
			result.Usage = &copy
		} else {
			addUsage(result.Usage, *slice.Usage)
		}
	}
	details, _ := json.Marshal(attempt.Details)
	fromHook := false
	entry := types.CompactionEntry{Summary: result.Summary, FirstKeptEntryID: result.FirstKeptEntryID, TokensBefore: result.TokensBefore, Details: details, FromHook: &fromHook, CustomInstructions: options.CustomInstructions, Usage: result.Usage, Remote: remote}
	if options.HarnessDigest != nil {
		render := options.HarnessDigest.RenderWithFingerprint()
		entry.HarnessDigest = &render.Digest
		entry.HarnessStateFingerprint = &render.StateFingerprint
	}
	return PreparedCompaction{Result: result, Entry: entry}
}

func addUsage(total *types.Usage, usage types.Usage) {
	total.Input = saturatingAdd(total.Input, usage.Input)
	total.Output = saturatingAdd(total.Output, usage.Output)
	total.CacheRead = saturatingAdd(total.CacheRead, usage.CacheRead)
	total.CacheWrite = saturatingAdd(total.CacheWrite, usage.CacheWrite)
	total.TotalTokens = saturatingAdd(total.TotalTokens, usage.TotalTokens)
	total.Cost.Input += usage.Cost.Input
	total.Cost.Output += usage.Cost.Output
	total.Cost.CacheRead += usage.Cost.CacheRead
	total.Cost.CacheWrite += usage.Cost.CacheWrite
	total.Cost.Total += usage.Cost.Total
}

// CommitAttempt verifies that the active branch still contains the captured leaf before appending its compaction row.
func CommitAttempt(session *SessionManager, attempt *CompactionAttempt, prepared PreparedCompaction, abort *agent.AbortSignal) (bool, error) {
	if err := agent.ThrowIfAbortedSignal(abort); err != nil {
		return false, err
	}
	if !session.CompactionPrefixIntact(attempt.PrefixLeaf) {
		return false, nil
	}
	if attempt.SemanticCompaction != nil {
		attempt.SemanticCompaction.Commit()
	}
	_, err := session.AppendCompaction(prepared.Entry)
	if err != nil {
		return false, err
	}
	return true, nil
}

// RebuiltContextAfterCompaction rebuilds the live context, retaining session-only rows until provider conversion.
func RebuiltContextAfterCompaction(session *SessionManager) []AgentMessage {
	return sessionContextMessagesToLoop(session.ActiveContext().Messages)
}
