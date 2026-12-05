package core

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

// CompactOptions controls a session compaction request.
type CompactOptions struct {
	Model              types.Model
	APIKey             *string
	CustomInstructions *string
	Settings           CompactionSettings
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
	return CompactionAttempt{SessionID: session.GetSessionID(), PrefixLeaf: leaf, Cut: prep.Cut, PreviousSummary: prep.PreviousSummary, PreviousCompaction: prep.PreviousCompaction, RecentStateAnchor: prep.RecentStateAnchor, History: history, TurnPrefixMessages: turnPrefix, TokensBefore: EstimateContextTokens(context.Messages).Tokens, Details: CompactionDetails{ReadFiles: readFiles, ModifiedFiles: modifiedFiles}, FirstKeptEntry: firstKept}, nil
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
}
func saturatingAdd(left, right uint64) uint64 {
	if ^uint64(0)-left < right {
		return ^uint64(0)
	}
	return left + right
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
	return session.ActiveContext().Messages
}
