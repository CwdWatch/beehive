package daemon

import (
	"encoding/json"
	"maps"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

// sessionFileSnapshot is an immutable, independently published view of store facts.
// It need not represent the same instant as a worker or engine snapshot.
type sessionFileSnapshot struct {
	entries                                        []SessionStoreEntry
	chain                                          []sessionChainLink
	leafIndex                                      int
	windowLoadedEntries                            int
	windowRetainedIDs                              map[string]bool
	window                                         *SessionWindowView
	windowed                                       bool
	Path, SessionID, LeafID                        string
	header                                         SessionHeader
	ActiveLeafID                                   string
	HasActiveLeaf                                  bool
	Goal                                           json.RawMessage
	MessageCount, CompactionCount                  int
	LastUserPromptMS                               uint64
	HasLastUserPrompt                              bool
	Name, FirstMessage, Created, ParentPath        string
	HasName, HasFirstMessage, HasParentPath        bool
	LastActivityMS                                 uint64
	HasLastActivity                                bool
	AnthropicWarning                               bool
	OwnUsage                                       *SessionUsageSummary
	contextTokens                                  uint64
	contextHasCompaction, contextPostUsagePositive bool
}

func (s *sessionFileSnapshot) foldContext(e SessionStoreEntry) {
	if e.Type == "compaction" {
		s.contextHasCompaction, s.contextPostUsagePositive = true, false
	}
	if e.Type != "message" {
		return
	}
	raw := e.Fields["message"]
	usage := types.ValidAssistantUsage(raw)
	if len(usage) > 0 {
		s.contextTokens = types.CalculateContextTokens(usage)
		if s.contextHasCompaction {
			s.contextPostUsagePositive = s.contextTokens > 0
		}
	} else {
		s.contextTokens += types.EstimateTokens(raw)
	}
}

func (s *sessionFileSnapshot) contextUsage(window *uint64) map[string]any {
	if window == nil || *window == 0 {
		return nil
	}
	var tokens, percent any
	if !s.contextHasCompaction || s.contextPostUsagePositive {
		tokens = s.contextTokens
		percent = float64(s.contextTokens) / float64(*window) * 100
	}
	return map[string]any{"tokens": tokens, "contextWindow": *window, "percent": percent}
}

func cloneSessionHeader(header SessionHeader) SessionHeader {
	if header.Version != nil {
		value := *header.Version
		header.Version = &value
	}
	if header.ParentSession != nil {
		value := *header.ParentSession
		header.ParentSession = &value
	}
	if header.RLMDepth != nil {
		value := *header.RLMDepth
		header.RLMDepth = &value
	}
	header.Git = append(json.RawMessage(nil), header.Git...)
	header.Rest.Keys = append([]string(nil), header.Rest.Keys...)
	if header.Rest.Values != nil {
		values := make(map[string]json.RawMessage, len(header.Rest.Values))
		for key, value := range header.Rest.Values {
			values[key] = append(json.RawMessage(nil), value...)
		}
		header.Rest.Values = values
	}
	return header
}

func (s *sessionFileSnapshot) detachedSessionFile() *SessionFile {
	byID := make(map[string]int, len(s.entries))
	for i, entry := range s.entries {
		byID[entry.ID] = i
	}
	return &SessionFile{Path: s.Path, Header: cloneSessionHeader(s.header), Entries: s.entries, byID: byID, chain: s.chain, LeafID: s.LeafID, leafCleared: !s.HasActiveLeaf, detachedWindow: s.window}
}

func (s *SessionFile) publishedSnapshot() *sessionFileSnapshot { return s.published.Load() }

// publishStoreState is used after hydration or branch changes, not on the append path.
func (s *SessionFile) publishStoreState() {
	if s.hasPending || s.childUsageRecovery.pending != nil {
		return
	}
	if len(s.chain) != len(s.Entries) {
		s.byID, s.chain = indexSessionEntries(s.Entries)
	}
	snap := &sessionFileSnapshot{Path: s.Path, SessionID: s.SessionID(), LeafID: s.LeafID, header: cloneSessionHeader(s.Header), MessageCount: s.MessageCount(), CompactionCount: s.CompactionCount(), Created: s.Header.Timestamp, AnthropicWarning: s.AnthropicWarningShown(), Goal: rawJSON(GoalStateInSessionStore(s))}
	snap.entries = s.Entries[:len(s.Entries):len(s.Entries)]
	snap.chain = s.chain[:len(s.chain):len(s.chain)]
	snap.leafIndex = -1
	if s.ActiveLeafID() != nil {
		if pos, ok := s.byID[s.LeafID]; ok {
			snap.leafIndex = pos
		}
	}
	window, windowed := s.windowView()
	snap.windowed = windowed
	if windowed {
		window.RetainedIDs = maps.Clone(window.RetainedIDs)
		window.DisplayRows = maps.Clone(window.DisplayRows)
		window.ServiceTier = cloneRaw(window.ServiceTier)
		window.OlderPathStats = cloneRaw(window.OlderPathStats)
		window.FirstMessage, window.Name, window.State = cloneString(window.FirstMessage), cloneString(window.Name), cloneString(window.State)
		if window.Model != nil {
			value := *window.Model
			window.Model = &value
		}
		if window.BoundaryModel != nil {
			value := *window.BoundaryModel
			window.BoundaryModel = &value
		}
		if window.LastTimestampMS != nil {
			value := *window.LastTimestampMS
			window.LastTimestampMS = &value
		}
		if window.LastUserPromptMS != nil {
			value := *window.LastUserPromptMS
			window.LastUserPromptMS = &value
		}
		snap.window = &window
		snap.windowLoadedEntries, snap.windowRetainedIDs = window.LoadedEntries, window.RetainedIDs
	}
	if leaf := s.ActiveLeafID(); leaf != nil {
		snap.ActiveLeafID, snap.HasActiveLeaf = *leaf, true
	}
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
	for _, entry := range s.Branch() {
		snap.foldContext(entry)
	}
	s.usageScan = &UsageScan{}
	for _, entry := range s.Entries {
		s.usageScan.foldStoreEntry(entry.Type, entry.ID, entry.Fields)
	}
	snap.OwnUsage = SessionUsageSummaryFrom(s.usageScan.totals().Own)
	if ts := s.LastUserPromptTimestamp(); ts != nil {
		snap.LastUserPromptMS = *ts
		snap.HasLastUserPrompt = true
	}
	s.published.Store(snap)
}

func (s *SessionFile) publishStoreAppend(e SessionStoreEntry) {
	s.publishStoreAppends([]SessionStoreEntry{e})
}

// publishStoreAppends folds only rows confirmed durable, then publishes one view.
func (s *SessionFile) publishStoreAppends(entries []SessionStoreEntry) {
	old := s.published.Load()
	if s.hasPending || s.childUsageRecovery.pending != nil {
		return
	}
	if old == nil {
		s.publishStoreState()
		return
	}
	if old.Path != s.Path || len(old.entries)+len(entries) != len(s.Entries) {
		return
	}
	if s.usageScan == nil {
		s.publishStoreState()
		return
	}
	snap := *old
	snap.entries = s.Entries[:len(s.Entries):len(s.Entries)]
	snap.chain = s.chain[:len(s.chain):len(s.chain)]
	snap.leafIndex = -1
	if s.ActiveLeafID() != nil {
		if pos, ok := s.byID[s.LeafID]; ok {
			snap.leafIndex = pos
		}
	}
	snap.Path, snap.SessionID, snap.LeafID = s.Path, s.SessionID(), s.LeafID
	snap.ActiveLeafID, snap.HasActiveLeaf = "", false
	if leaf := s.ActiveLeafID(); leaf != nil {
		snap.ActiveLeafID, snap.HasActiveLeaf = *leaf, true
	}
	snap.Created = s.Header.Timestamp
	snap.ParentPath, snap.HasParentPath = "", false
	if p := s.Header.ParentSession; p != nil {
		snap.ParentPath, snap.HasParentPath = *p, true
	}
	recalculateContext := false
	for _, e := range entries {
		s.usageScan.foldStoreEntry(e.Type, e.ID, e.Fields)
		if WarningShownRow(e) {
			snap.AnthropicWarning = true
		}
		if e.Type == "child_usage_attributed" {
			recalculateContext = true
		} else if !recalculateContext {
			snap.foldContext(e)
		}
		if state := goalStateFromStoreEntry(e); state != nil {
			snap.Goal = rawJSON(state)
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
	}
	if recalculateContext {
		snap.contextTokens, snap.contextHasCompaction, snap.contextPostUsagePositive = 0, false, false
		for _, entry := range s.Branch() {
			snap.foldContext(entry)
		}
	}
	snap.OwnUsage = SessionUsageSummaryFrom(s.usageScan.totals().Own)
	s.published.Store(&snap)
}

// cloneSessionFile makes a detached shallow copy without copying atomic state.
func cloneSessionFile(s *SessionFile) *SessionFile {
	return &SessionFile{Path: s.Path, Header: s.Header, Entries: s.Entries, byID: s.byID, chain: s.chain, LeafID: s.LeafID, leafCleared: s.leafCleared, pendingStart: s.pendingStart, hasPending: s.hasPending, pendingRewrite: s.pendingRewrite, childUsageRecovery: s.childUsageRecovery}
}
