package core

import (
	"sync"
	"time"
	"unicode/utf16"
)

const RlmProgressNoteMinIntervalMS uint64 = 10000

type RlmProgressNoteResult struct {
	Accepted     bool    `json:"accepted"`
	RetryAfterMS *uint64 `json:"retryAfterMs,omitempty"`
}
type RlmProgressNotes struct {
	mu     sync.Mutex
	lastAt time.Time
	latest *RlmProgressNote
}
type RlmProgressNote struct {
	Message   string
	Timestamp uint64
}

func (n *RlmProgressNotes) Note(message string, nowMS uint64) RlmProgressNoteResult {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.lastAt.IsZero() {
		elapsed := uint64(time.Since(n.lastAt).Milliseconds())
		if elapsed < RlmProgressNoteMinIntervalMS {
			r := RlmProgressNoteMinIntervalMS - elapsed
			return RlmProgressNoteResult{RetryAfterMS: &r}
		}
	}
	n.lastAt = time.Now()
	n.latest = &RlmProgressNote{message, nowMS}
	return RlmProgressNoteResult{Accepted: true}
}
func (n *RlmProgressNotes) LatestNote() *RlmProgressNote {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.latest == nil {
		return nil
	}
	v := *n.latest
	return &v
}
func (n *RlmProgressNotes) Clear()   { n.mu.Lock(); defer n.mu.Unlock(); n.latest = nil }
func UTF16Length(message string) int { return len(utf16.Encode([]rune(message))) }
