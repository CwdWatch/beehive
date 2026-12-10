package daemon

import (
	"strings"
	"time"
)

// sessionFileSnapshot is an immutable, independently published view of store facts.
// It need not represent the same instant as a worker or engine snapshot.
type sessionFileSnapshot struct {
	Path, SessionID, LeafID                 string
	MessageCount, CompactionCount           int
	LastUserPromptMS                        uint64
	HasLastUserPrompt                       bool
	Name, FirstMessage, Created, ParentPath string
	HasName, HasFirstMessage, HasParentPath bool
	LastActivityMS                          uint64
	HasLastActivity                         bool
	AnthropicWarning                        bool
}

func (s *SessionFile) publishedSnapshot() *sessionFileSnapshot { return s.published.Load() }

// publishStoreState is used after hydration or branch changes, not on the append path.
func (s *SessionFile) publishStoreState() {
	snap := &sessionFileSnapshot{Path: s.Path, SessionID: s.SessionID(), LeafID: s.LeafID, MessageCount: s.MessageCount(), CompactionCount: s.CompactionCount(), Created: s.Header.Timestamp, AnthropicWarning: s.AnthropicWarningShown()}
	if p := s.Header.ParentSession; p != nil {
		snap.ParentPath, snap.HasParentPath = *p, true
	}
	if p := s.SessionName(); p != nil {
		snap.Name, snap.HasName = *p, true
	}
	if p := s.FirstMessage(); p != nil {
		snap.FirstMessage, snap.HasFirstMessage = *p, true
	}
	if p := s.ScanMessageScalars().LastTimestampMS; p != nil {
		snap.LastActivityMS, snap.HasLastActivity = *p, true
	}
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
	snap.Created = s.Header.Timestamp
	snap.ParentPath, snap.HasParentPath = "", false
	if p := s.Header.ParentSession; p != nil {
		snap.ParentPath, snap.HasParentPath = *p, true
	}
	if e.Type == "session_info" {
		snap.Name = strings.TrimSpace(rawStringValue(e.Fields["name"]))
		snap.HasName = snap.Name != ""
	}
	if raw, ok := entryMessageRaw(e); ok && messageRoleValue(raw) == "user" && !snap.HasFirstMessage {
		if _, windowed := s.windowView(); !windowed {
			if text := messageContentText(rawObject(raw)["content"]); text != "" {
				snap.FirstMessage, snap.HasFirstMessage = text, true
			}
		}
	}
	if raw, ok := displayMessage(e); ok {
		if ts := MessageTimestampMS(raw); ts != nil {
			snap.LastActivityMS, snap.HasLastActivity = *ts, true
		}
	}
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
