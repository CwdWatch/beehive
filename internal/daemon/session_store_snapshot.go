package daemon

import "time"

// sessionFileSnapshot is an immutable, independently published view of store facts.
// It need not represent the same instant as a worker or engine snapshot.
type sessionFileSnapshot struct {
	Path, SessionID, LeafID       string
	MessageCount, CompactionCount int
	LastUserPromptMS              uint64
	HasLastUserPrompt             bool
}

func (s *SessionFile) publishedSnapshot() *sessionFileSnapshot { return s.published.Load() }

// publishStoreState is used after hydration or branch changes, not on the append path.
func (s *SessionFile) publishStoreState() {
	snap := &sessionFileSnapshot{Path: s.Path, SessionID: s.SessionID(), LeafID: s.LeafID, MessageCount: s.MessageCount(), CompactionCount: s.CompactionCount()}
	if ts := s.LastUserPromptTimestamp(); ts != nil {
		snap.LastUserPromptMS = *ts
		snap.HasLastUserPrompt = true
	}
	s.published.Store(snap)
}

func (s *SessionFile) publishStoreAppend(e SessionStoreEntry) {
	old := s.published.Load()
	if old == nil {
		s.publishStoreState()
		return
	}
	snap := *old
	snap.Path, snap.SessionID, snap.LeafID = s.Path, s.SessionID(), s.LeafID
	if e.Type == "message" {
		snap.MessageCount++
	}
	if e.Type == "compaction" {
		snap.CompactionCount++
	}
	if raw, ok := entryMessageRaw(e); ok && messageRoleValue(raw) == "user" {
		snap.LastUserPromptMS, snap.HasLastUserPrompt = 0, false
		if ts := MessageTimestampMS(raw); ts != nil {
			snap.LastUserPromptMS, snap.HasLastUserPrompt = *ts, true
		} else if t, err := time.Parse(time.RFC3339Nano, rawStringValue(rawObject(raw)["timestamp"])); err == nil && t.UnixMilli() > 0 {
			snap.LastUserPromptMS, snap.HasLastUserPrompt = uint64(t.UnixMilli()), true
		}
	}
	s.published.Store(&snap)
}

// cloneSessionFile makes a detached shallow copy without copying atomic state.
func cloneSessionFile(s *SessionFile) *SessionFile {
	return &SessionFile{Path: s.Path, Header: s.Header, Entries: s.Entries, byID: s.byID, chain: s.chain, LeafID: s.LeafID, leafCleared: s.leafCleared, childUsageRecovery: s.childUsageRecovery}
}
