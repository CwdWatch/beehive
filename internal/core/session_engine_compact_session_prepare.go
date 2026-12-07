package core

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

// CompactSkip identifies why compaction preparation could not proceed.
type CompactSkip uint8

const (
	CompactSkipAlreadyCompacted CompactSkip = iota
	CompactSkipTooShort
)

func (s CompactSkip) UserMessage() string {
	if s == CompactSkipAlreadyCompacted {
		return "Already compacted"
	}
	return "Session is too short to compact — try again once it grows"
}
func (s CompactSkip) RequestReason() string {
	if s == CompactSkipAlreadyCompacted {
		return "already compacted"
	}
	return "session is too short to compact"
}

func (s CompactSkip) Error() string { return s.RequestReason() }

// CompactionPreparation contains the resolved cut and iterative summary anchors.
type CompactionPreparation struct {
	Cut                CutPointResult
	BoundaryStart      int
	PreviousSummary    *string
	PreviousCompaction *types.CompactionEntry
	RecentStateAnchor  *string
}

type compactSessionMessage struct {
	Role       string
	TextBlocks []string
	Loop       AgentMessage
}

func entryFieldsJSON(entry FileEntry) []byte { data, _ := json.Marshal(entry.Fields); return data }
func messageFromEntry(entry FileEntry) *compactSessionMessage {
	switch entry.Type {
	case "message":
		raw := entry.Fields.Values["message"]
		var message AgentMessage
		if json.Unmarshal(raw, &message) != nil || message.RoleName() == "" {
			if converted, ok := SessionEntryToLoop(types.AgentMessage{Raw: raw}); ok {
				message = converted
			} else {
				return nil
			}
		}
		message = summaryMessage(message)
		compact := &compactSessionMessage{Role: message.RoleName(), Loop: message}
		if compact.Role == "assistant" {
			var parts []agent.AssistantContent
			if json.Unmarshal(message.Content, &parts) == nil {
				for _, part := range parts {
					if part.Text != nil {
						compact.TextBlocks = append(compact.TextBlocks, part.Text.Text)
					}
				}
			}
		}
		if compact.Role == "user" {
			compact.TextBlocks = append(compact.TextBlocks, UserText(message.Content))
		}
		return compact
	case "custom_message":
		kind := rawString(entry.Fields.Values, "customType")
		if kind == "harness_digest" || kind == IPYTHON_STATE_CUSTOM_TYPE {
			return nil
		}
		var custom types.CustomMessage
		if json.Unmarshal(entryFieldsJSON(entry), &custom) != nil {
			return nil
		}
		row, ok := SessionMessageToLoop(SessionAgentMessage{Custom: custom})
		if !ok {
			return nil
		}
		return &compactSessionMessage{Role: "custom", Loop: row}
	case "branch_summary":
		summary := rawString(entry.Fields.Values, "summary")
		payload, _ := json.Marshal(map[string]any{"summary": summary, "fromId": rawString(entry.Fields.Values, "fromId")})
		row := AgentMessage{Role: "branchSummary", Content: payload}
		return &compactSessionMessage{Role: "branchSummary", TextBlocks: []string{summary}, Loop: row}
	default:
		return nil
	}
}

// PrepareCompaction resolves the retained cut and prior-summary anchors without invoking a model.
func PrepareCompaction(entries []FileEntry, keepRecentTokens uint64) (CompactionPreparation, error) {
	if len(entries) > 0 && entries[len(entries)-1].Type == "compaction" {
		return CompactionPreparation{}, CompactSkipAlreadyCompacted
	}
	start := 0
	if len(entries) > 0 && entries[0].Type == "session" {
		start = 1
	}
	prevIndex := -1
	for i := range entries {
		if entries[i].Type == "compaction" {
			prevIndex = i
		}
	}
	boundary := start
	var previous *string
	var prior *types.CompactionEntry
	if prevIndex >= 0 {
		var parsed types.CompactionEntry
		if json.Unmarshal(entryFieldsJSON(entries[prevIndex]), &parsed) == nil {
			prior = &parsed
			id := parsed.FirstKeptEntryID
			found := -1
			for i := range entries {
				if entries[i].ID == id {
					found = i
					break
				}
			}
			boundary = found
			if boundary < 0 {
				boundary = prevIndex + 1
			}
			stripped := StripFileListBlocks(parsed.Summary)
			if stripped != "" {
				previous = &stripped
			}
		} else {
			boundary = prevIndex + 1
		}
	}
	cut := FindCutPoint(entries, boundary, len(entries), keepRecentTokens)
	historyEnd := cut.FirstKeptEntryIndex
	if cut.IsSplitTurn && cut.TurnStartIndex != nil {
		historyEnd = *cut.TurnStartIndex
	}
	hasMessages := false
	for i := boundary; i < historyEnd; i++ {
		if messageFromEntry(entries[i]) != nil {
			hasMessages = true
			break
		}
	}
	if !hasMessages && cut.IsSplitTurn {
		for i := historyEnd; i < cut.FirstKeptEntryIndex; i++ {
			if messageFromEntry(entries[i]) != nil {
				hasMessages = true
				break
			}
		}
	}
	anchor := ExtractRecentStateAnchor(entries, cut.FirstKeptEntryIndex, len(entries))
	if !hasMessages && previous == nil {
		return CompactionPreparation{}, CompactSkipTooShort
	}
	return CompactionPreparation{Cut: cut, BoundaryStart: boundary, PreviousSummary: previous, PreviousCompaction: prior, RecentStateAnchor: anchor}, nil
}

// ComputeCut returns the active branch cut and its token estimate.
func ComputeCut(session *SessionManager, keepRecentTokens uint64) (CutPointResult, uint64) {
	entries := session.RetainedEntries()
	start := 0
	if len(entries) > 0 && entries[0].Type == "session" {
		start = 1
	}
	cut := FindCutPoint(entries, start, len(entries), keepRecentTokens)
	context := BuildSessionContext(entries, session.GetLeafID())
	return cut, estimateSessionContextTokens(context.Messages).Tokens
}

func sessionContextMessagesToLoop(messages []types.AgentMessage) []AgentMessage {
	loopMessages := make([]AgentMessage, 0, len(messages))
	for _, message := range messages {
		var converted AgentMessage
		if len(message.Raw) != 0 && json.Unmarshal(message.Raw, &converted) == nil {
			if message.Role == "compactionSummary" {
				converted.Content = append(json.RawMessage(nil), message.Raw...)
			}
			loopMessages = append(loopMessages, converted)
		}
	}
	return loopMessages
}

func estimateSessionContextTokens(messages []types.AgentMessage) ContextTokensEstimate {
	return EstimateContextTokens(sessionContextMessagesToLoop(messages))
}
