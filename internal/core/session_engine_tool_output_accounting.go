package core

import "sync"

const legacyToolOutputNoticePrefix = "[tool-output-pressure] Tool results use about "

// IsLegacyToolOutputNotice recognizes old transcript-only retention reminders.
func IsLegacyToolOutputNotice(text string) bool {
	return len(text) >= len(legacyToolOutputNoticePrefix) && text[:len(legacyToolOutputNoticePrefix)] == legacyToolOutputNoticePrefix && len(text) >= len("for transcript-only output.") && text[len(text)-len("for transcript-only output."):] == "for transcript-only output."
}

type toolResultRecord struct {
	ID        string
	Timestamp *uint64
	Tokens    uint64
	Released  bool
}

// ToolOutputAccounting tracks retained result-body tokens and release receipts.
type ToolOutputAccounting struct {
	mu                              sync.Mutex
	records                         []toolResultRecord
	liveTokens, resultsSinceRelease uint64
	lastRelease                     *string
}

func (a *ToolOutputAccounting) Stats() ToolOutputStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return ToolOutputStats{Tokens: a.liveTokens, ResultsSinceRelease: a.resultsSinceRelease, LastRelease: a.lastRelease}
}

// RecordResult accounts a new result after applying whether its body was released.
func (a *ToolOutputAccounting) RecordResult(id string, timestamp *uint64, tokens uint64, release string) ToolOutputStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	released := release != ""
	if released {
		a.resultsSinceRelease = 0
		x := release
		a.lastRelease = &x
	} else {
		a.resultsSinceRelease++
	}
	if !released {
		a.liveTokens += tokens
	}
	a.records = append(a.records, toolResultRecord{ID: id, Timestamp: timestamp, Tokens: tokens, Released: released})
	return ToolOutputStats{Tokens: a.liveTokens, ResultsSinceRelease: a.resultsSinceRelease, LastRelease: a.lastRelease}
}
