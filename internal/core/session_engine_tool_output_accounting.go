package core

import (
	"encoding/json"
	"sync"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

const legacyToolOutputNoticePrefix = "[tool-output-pressure] Tool results use about "

// IsLegacyToolOutputNotice recognizes old transcript-only retention reminders.
func IsLegacyToolOutputNotice(text string) bool {
	return len(text) >= len(legacyToolOutputNoticePrefix) && text[:len(legacyToolOutputNoticePrefix)] == legacyToolOutputNoticePrefix && len(text) >= len("for transcript-only output.") && text[len(text)-len("for transcript-only output."):] == "for transcript-only output."
}

type trackedToolResult struct {
	ID        string
	Timestamp *uint64
	Tokens    uint64
	Released  bool
}

type toolOutputAccountingState struct {
	mu                              sync.Mutex
	records                         []trackedToolResult
	liveTokens, resultsSinceRelease uint64
	lastRelease                     *string
}

// ToolOutputAccounting wires result landing and history changes to a live token meter.
type ToolOutputAccounting struct {
	Landing        agent.ToolResultLandingFn
	HistoryChanged agent.MessageHistoryChangedFn
	Stats          *ToolOutputStats
	state          *toolOutputAccountingState
}

// NewToolOutputAccounting creates the live meter used by the session's agent loop.
func NewToolOutputAccounting() ToolOutputAccounting {
	stats := &ToolOutputStats{mu: &sync.RWMutex{}}
	state := &toolOutputAccountingState{}
	accounting := ToolOutputAccounting{Stats: stats, state: state}
	accounting.HistoryChanged = func(messages []agent.AgentMessage) {
		state.mu.Lock()
		state.rebuild(messages)
		publishToolOutputStats(stats, state.snapshot())
		state.mu.Unlock()
	}
	accounting.Landing = func(message *agent.ToolResultMessage, prefix []agent.AgentMessage, batchPrefix []agent.ToolResultMessage, _ agent.Model) {
		ResolveLoopTailRelease(message, prefix)
		state.mu.Lock()
		snapshot := state.land(message, prefix, batchPrefix)
		publishToolOutputStats(stats, snapshot)
		state.mu.Unlock()
	}
	return accounting
}

func (s *ToolOutputStats) snapshot() ToolOutputStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return ToolOutputStats{Tokens: s.Tokens, ResultsSinceRelease: s.ResultsSinceRelease, LastRelease: s.LastRelease}
}

func publishToolOutputStats(destination *ToolOutputStats, snapshot ToolOutputStats) {
	destination.mu.Lock()
	destination.Tokens = snapshot.Tokens
	destination.ResultsSinceRelease = snapshot.ResultsSinceRelease
	destination.LastRelease = snapshot.LastRelease
	destination.mu.Unlock()
}

func (s *toolOutputAccountingState) snapshot() ToolOutputStats {
	return ToolOutputStats{Tokens: s.liveTokens, ResultsSinceRelease: s.resultsSinceRelease, LastRelease: s.lastRelease}
}

func (s *toolOutputAccountingState) land(message *agent.ToolResultMessage, prefix []agent.AgentMessage, batchPrefix []agent.ToolResultMessage) ToolOutputStats {
	if !s.prefixMatches(prefix, batchPrefix) {
		s.rebuild(prefix)
		for i := range batchPrefix {
			s.trackExisting(&batchPrefix[i])
		}
	}
	s.recordResult(message)
	released := s.applyRelease(message)
	tokens := uint64(0)
	if !released {
		tokens = resultTokens(message)
	}
	s.liveTokens += tokens
	s.records = append(s.records, trackedToolResult{ID: message.ToolCallID, Timestamp: resultTimestamp(message), Tokens: tokens, Released: released})
	return s.snapshot()
}

func (s *toolOutputAccountingState) recordResult(result *agent.ToolResultMessage) {
	if kind := releaseKind(result); kind != nil {
		s.resultsSinceRelease = 0
		s.lastRelease = kind
	} else {
		s.resultsSinceRelease++
	}
}

func (s *toolOutputAccountingState) prefixMatches(prefix []agent.AgentMessage, batchPrefix []agent.ToolResultMessage) bool {
	index := 0
	for _, message := range prefix {
		if message.ToolResult == nil {
			continue
		}
		if index >= len(s.records) || s.records[index].ID != message.ToolResult.ToolCallID || !sameTimestamp(s.records[index].Timestamp, resultTimestamp(message.ToolResult)) {
			return false
		}
		index++
	}
	for i := range batchPrefix {
		result := &batchPrefix[i]
		if index >= len(s.records) || s.records[index].ID != result.ToolCallID || !sameTimestamp(s.records[index].Timestamp, resultTimestamp(result)) {
			return false
		}
		index++
	}
	return index == len(s.records)
}

func (s *toolOutputAccountingState) rebuild(prefix []agent.AgentMessage) {
	mask := LoopReleaseMask(prefix)
	records := make([]trackedToolResult, 0)
	s.liveTokens, s.resultsSinceRelease, s.lastRelease = 0, 0, nil
	for index := range prefix {
		result := prefix[index].ToolResult
		if result == nil {
			continue
		}
		effect := releaseEffect(mask, index)
		released := effect != ReleaseEffectKeep
		if effect != ReleaseEffectOmit {
			s.recordResult(result)
		}
		tokens := uint64(0)
		if !released {
			tokens = resultTokens(result)
			s.liveTokens += tokens
		}
		records = append(records, trackedToolResult{ID: result.ToolCallID, Timestamp: resultTimestamp(result), Tokens: tokens, Released: released})
	}
	s.records = records
}

func (s *toolOutputAccountingState) trackExisting(result *agent.ToolResultMessage) {
	released := s.applyRelease(result)
	tokens := uint64(0)
	if !released {
		tokens = resultTokens(result)
	}
	s.recordResult(result)
	s.liveTokens += tokens
	s.records = append(s.records, trackedToolResult{ID: result.ToolCallID, Timestamp: resultTimestamp(result), Tokens: tokens, Released: released})
}

func (s *toolOutputAccountingState) applyRelease(result *agent.ToolResultMessage) bool {
	directive := LoopReleaseDirective(result)
	if directive == nil {
		return false
	}
	switch directive.Kind {
	case ReleaseToolOutputsLast:
		if len(s.records) > 0 {
			s.releaseIndex(len(s.records) - 1)
		}
	case ReleaseToolOutputsAll:
		for index := range s.records {
			s.releaseIndex(index)
		}
	case ReleaseToolOutputsExplicit:
		for index := range s.records {
			for _, id := range directive.IDs {
				if id == s.records[index].ID {
					s.releaseIndex(index)
					break
				}
			}
		}
	case ReleaseToolOutputsExchanges:
		for _, exchange := range ReleasedExchangeKeys(directive.Exchanges) {
			for index := range s.records {
				if s.records[index].ID == exchange.ToolCallID && s.records[index].Timestamp != nil && *s.records[index].Timestamp == exchange.ResultTimestamp {
					s.releaseIndex(index)
				}
			}
		}
	case ReleaseToolOutputsCurrent:
		return true
	}
	return false
}

func (s *toolOutputAccountingState) releaseIndex(index int) {
	result := &s.records[index]
	if result.Released {
		return
	}
	result.Released = true
	if s.liveTokens >= result.Tokens {
		s.liveTokens -= result.Tokens
	} else {
		s.liveTokens = 0
	}
	result.Tokens = 0
}

func releaseKind(result *agent.ToolResultMessage) *string {
	directive := LoopReleaseDirective(result)
	if directive == nil {
		return nil
	}
	var kind string
	switch directive.Kind {
	case ReleaseToolOutputsLast:
		kind = "last"
	case ReleaseToolOutputsAll:
		kind = "all"
	case ReleaseToolOutputsCurrent:
		kind = "current"
	case ReleaseToolOutputsExplicit:
		kind = "explicit"
	case ReleaseToolOutputsExchanges:
		kind = "tail"
	case ReleaseToolOutputsTail:
		kind = "tail"
	}
	return &kind
}

func resultTokens(result *agent.ToolResultMessage) uint64 {
	var chars uint64
	for _, content := range result.Content {
		switch content.Type {
		case "text":
			if content.Text == nil || IsLegacyToolOutputNotice(content.Text.Text) {
				continue
			}
			chars += uint64(utf8.RuneCountInString(content.Text.Text))
		case "image":
			chars += 4800
		case "video":
			chars += types.VideoEstimatedTokens * 4
		}
	}
	return (chars + 3) / 4
}

func resultTimestamp(result *agent.ToolResultMessage) *uint64 {
	if result.Timestamp < 0 {
		return nil
	}
	timestamp := uint64(result.Timestamp)
	return &timestamp
}

func sameTimestamp(left, right *uint64) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

// ParseReleaseDirective marshals structured tool metadata before applying the shared parser.
func ParseReleaseDirective(details any, toolName string, isError bool) *ReleaseToolOutputs {
	raw, err := json.Marshal(details)
	if err != nil {
		return nil
	}
	return ParseReleaseToolOutputs(raw, toolName, isError)
}
