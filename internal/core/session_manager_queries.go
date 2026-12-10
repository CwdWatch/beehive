package core

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

func (m *SessionManager) ActiveContext() SessionContext {
	context := buildSessionContext(m.fileEntries, m.getLeafID())
	if m.window != nil && !m.window.FullHistory() {
		settings := m.window.Settings()
		context.ThinkingLevel = settings.ThinkingLevel
		context.ServiceTier = settings.ServiceTier
		context.Model = settings.Model
	}
	return context
}
func (m *SessionManager) HistorySnapshot() ([]types.FileEntry, error) {
	retained := append([]types.FileEntry(nil), m.fileEntries...)
	if m.window == nil {
		return retained, nil
	}
	if m.window.RetainedWholeFile() && m.appendOwnership == SessionLeaseHeld {
		return retained, nil
	}
	store, err := DefaultTranscripts()
	if err != nil {
		return nil, err
	}
	header, err := store.Header(context.Background(), m.sessionID)
	if err != nil {
		return nil, err
	}
	lines, _, err := store.Lines(context.Background(), m.sessionID, 0)
	if err != nil {
		return nil, err
	}
	entries := parseSessionEntries(header + "\n" + strings.Join(lines, "\n"))
	ids := map[string]bool{}
	for _, entry := range entries {
		if entry.ID != "" {
			ids[entry.ID] = true
		}
	}
	for _, entry := range retained {
		if entry.ID != "" && !ids[entry.ID] {
			entries = append(entries, entry)
			ids[entry.ID] = true
		}
	}
	return entries, nil
}
func (m *SessionManager) RefineTranscriptParts() (RefineTranscriptParts, error) {
	retainedServes := m.window == nil || (m.window.RetainedWholeFile() && m.appendOwnership == SessionLeaseHeld)
	entries := m.fileEntries
	if !retainedServes {
		var err error
		entries, err = m.HistorySnapshot()
		if err != nil {
			return RefineTranscriptParts{}, err
		}
	}
	parts := RefineTranscriptParts{Messages: make([]types.AgentMessage, 0), RefinementHistory: sessionRefinementHistory(entries)}
	for _, entry := range entries {
		if entry.Type != "message" {
			continue
		}
		var message types.AgentMessage
		if json.Unmarshal(entry.Fields.Values["message"], &message) == nil {
			parts.Messages = append(parts.Messages, message)
		}
	}
	return parts, nil
}
func sessionRefinementHistory(entries []types.FileEntry) []RefinementResult {
	var results []RefinementResult
	for _, entry := range entries {
		if entry.Type != "custom" || rawString(entry.Fields.Values, "customType") != "beehive.refinement" {
			continue
		}
		var result RefinementResult
		if json.Unmarshal(entry.Fields.Values["data"], &result) == nil {
			results = append(results, result)
		}
	}
	return results
}
func (m *SessionManager) RetainedEntries() []types.FileEntry { return m.fileEntries }
func (m *SessionManager) HasThinkingLevel() bool {
	if m.window != nil && m.window.HasThinkingLevel() {
		return true
	}
	for _, entry := range m.activeBranchEntries() {
		if entry.Type == "thinking_level_change" {
			return true
		}
	}
	return false
}
func (m *SessionManager) HasServiceTier() bool {
	if m.window != nil && m.window.HasServiceTier() {
		return true
	}
	for _, entry := range m.activeBranchEntries() {
		if entry.Type == "service_tier_change" {
			return true
		}
	}
	return false
}
func (m *SessionManager) activeBranchEntries() []*types.FileEntry {
	var reverse []*types.FileEntry
	visited := map[int]bool{}
	current := m.leafID
	for current != nil {
		index, ok := m.byID[*current]
		if !ok || index < 0 || index >= len(m.fileEntries) || visited[index] {
			break
		}
		visited[index] = true
		entry := &m.fileEntries[index]
		reverse = append(reverse, entry)
		current = entry.ParentID
	}
	for i, j := 0, len(reverse)-1; i < j; i, j = i+1, j-1 {
		reverse[i], reverse[j] = reverse[j], reverse[i]
	}
	return reverse
}
func (m *SessionManager) CompactionPrefixIntact(prefixLeaf *string) bool {
	if prefixLeaf == nil {
		return m.leafID == nil
	}
	visited := map[string]bool{}
	current := m.leafID
	for current != nil {
		id := *current
		if visited[id] {
			return false
		}
		visited[id] = true
		index, ok := m.byID[id]
		if !ok || index < 0 || index >= len(m.fileEntries) {
			return false
		}
		if id == *prefixLeaf {
			return true
		}
		entry := m.fileEntries[index]
		if entry.Type == "compaction" {
			return false
		}
		current = entry.ParentID
	}
	return false
}
func (m *SessionManager) ActiveGoalState() *types.GoalState {
	if m.window != nil {
		return m.window.GoalState()
	}
	branch := m.activeBranchEntries()
	for i := len(branch) - 1; i >= 0; i-- {
		entry := branch[i]
		if entry.Type != "custom" || rawString(entry.Fields.Values, "customType") != GoalStateCustomType {
			continue
		}
		var data any
		if json.Unmarshal(entry.Fields.Values["data"], &data) != nil || !IsPersistedGoalState(data) {
			continue
		}
		var state types.GoalState
		if json.Unmarshal(entry.Fields.Values["data"], &state) != nil {
			continue
		}
		state = NormalizeGoalState(state)
		return &state
	}
	return nil
}
func (m *SessionManager) LatestQuotaPark() *PersistedQuotaPark {
	branch := make([]types.FileEntry, 0)
	for _, entry := range m.activeBranchEntries() {
		branch = append(branch, *entry)
	}
	scan := ScanQuotaParkEntries(branch)
	if scan.Park != nil {
		return scan.Park
	}
	if scan.Resumed {
		return nil
	}
	if m.window == nil {
		return nil
	}
	metadata := m.window.MetadataEntries()
	for i := len(metadata) - 1; i >= 0; i-- {
		var entry types.FileEntry
		if json.Unmarshal([]byte(metadata[i]), &entry) != nil {
			continue
		}
		scan := ScanQuotaParkEntries([]types.FileEntry{entry})
		if scan.Park != nil {
			return scan.Park
		}
		if scan.Resumed {
			return nil
		}
	}
	return nil
}
func (m *SessionManager) LatestGitContext() *types.GitContext {
	if git := m.activeGitContext(); git != nil {
		return git
	}
	if m.window != nil {
		metadata := m.window.MetadataEntries()
		for i := len(metadata) - 1; i >= 0; i-- {
			var entry types.FileEntry
			if json.Unmarshal([]byte(metadata[i]), &entry) == nil && entry.Type == "git_state" {
				var git types.GitContext
				if json.Unmarshal(entry.Fields.Values["git"], &git) == nil {
					return &git
				}
			}
		}
	}
	if header := m.getHeader(); header != nil {
		return header.Git
	}
	return nil
}
func (m *SessionManager) StaleActiveGoalFailure() *string {
	branch := make([]types.FileEntry, 0)
	for _, entry := range m.activeBranchEntries() {
		branch = append(branch, *entry)
	}
	return StaleActiveGoalFailure(branch)
}
func (m *SessionManager) HasNonBootstrapEntries() bool {
	if m.window != nil && m.window.HasNonBootstrapEntries() {
		return true
	}
	for _, entry := range m.fileEntries {
		switch entry.Type {
		case "session", "model_change", "thinking_level_change", "service_tier_change":
		default:
			return true
		}
	}
	return false
}
func (m *SessionManager) RefinementHistory() []RefinementResult {
	var history []RefinementResult
	if m.window != nil {
		for _, line := range m.window.MetadataEntries() {
			var entry types.FileEntry
			if json.Unmarshal([]byte(line), &entry) == nil {
				history = append(history, sessionRefinementHistory([]types.FileEntry{entry})...)
			}
		}
	}
	history = append(history, sessionRefinementHistory(m.fileEntries)...)
	return history
}
func (m *SessionManager) IsFullHistory() bool { return m.window == nil }
func (m *SessionManager) EnsureFullHistory() error {
	if m.window == nil {
		return nil
	}
	window := m.window
	if err := window.EnsureFullHistory(); err != nil {
		return err
	}
	entries := append([]types.FileEntry(nil), window.entries...)
	loaded := map[string]bool{}
	for _, entry := range entries {
		if id := entry.EntryID(); id != nil {
			loaded[*id] = true
		}
	}
	for _, entry := range m.fileEntries {
		if id := entry.EntryID(); id != nil && !loaded[*id] {
			entries = append(entries, entry)
			loaded[*id] = true
		}
	}
	leaf := m.leafID
	m.refreshHasAssistantEntry(entries)
	m.fileEntries = entries
	m.window = nil
	m.buildIndex()
	m.leafID = leaf
	return nil
}
func (m *SessionManager) GetSessionArtifactDir() *string {
	if !m.persist {
		return nil
	}
	parent := filepath.Dir(m.sessionDir)
	root := filepath.Join(parent, "session-artifacts", m.sessionID)
	return &root
}
func (m *SessionManager) GetCWD() string          { return m.cwd }
func (m *SessionManager) GetSessionDir() string   { return m.sessionDir }
func (m *SessionManager) GetSessionID() string    { return m.sessionID }
func (m *SessionManager) GetSessionFile() *string { return m.sessionFilePath() }
func (m *SessionManager) GetEntries() []types.FileEntry {
	if m.window != nil {
		panic("hydrate full session history before this operation")
	}
	out := make([]types.FileEntry, 0, len(m.fileEntries))
	for _, entry := range m.fileEntries {
		if entry.Type != "session" {
			out = append(out, entry)
		}
	}
	return out
}
func (m *SessionManager) GetAllEntries() []types.FileEntry {
	if m.window != nil {
		panic("hydrate full session history before this operation")
	}
	return m.fileEntries
}
func (m *SessionManager) LateSentAgentMessages() []PersistedSentAgentMessage {
	return ScanSentAgentMessageEntries(copyEntries(m.activeBranchEntries()))
}
func copyEntries(entries []*types.FileEntry) []types.FileEntry {
	out := make([]types.FileEntry, len(entries))
	for i, e := range entries {
		out[i] = *e
	}
	return out
}
func (m *SessionManager) GetLeafID() *string              { return m.getLeafID() }
func (m *SessionManager) GetHeader() *types.SessionHeader { return m.getHeader() }
func (m *SessionManager) GetSessionName() *string {
	if name, found := sessionNameInEntriesReverse(m.fileEntries); found {
		return name
	}
	if m.window != nil {
		for i := len(m.window.MetadataEntries()) - 1; i >= 0; i-- {
			var entry types.FileEntry
			if json.Unmarshal([]byte(m.window.MetadataEntries()[i]), &entry) == nil && entry.Type == "session_info" {
				var name *string
				_ = json.Unmarshal(entry.Fields.Values["name"], &name)
				return name
			}
		}
	}
	return nil
}
func sessionNameInEntriesReverse(entries []types.FileEntry) (*string, bool) {
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Type == "session_info" {
			var name *string
			_ = json.Unmarshal(entries[i].Fields.Values["name"], &name)
			return name, true
		}
	}
	return nil, false
}

func (m *SessionManager) GetEntryByID(id string) *types.FileEntry {
	if m.window != nil {
		panic("hydrate full session history before this operation")
	}
	return m.getEntryByID(id)
}
func (m *SessionManager) SessionArtifactDirectory() *string   { return m.GetSessionArtifactDir() }
func (m *SessionManager) GetLabelValue(target string) *string { return m.GetLabel(target) }
func (m *SessionManager) GetLeafString() string {
	if m.leafID == nil {
		return ""
	}
	return *m.leafID
}
func (m *SessionManager) ValidateCompactionPrefix(prefix *string) error {
	if !m.CompactionPrefixIntact(prefix) {
		return fmt.Errorf("compaction prefix is no longer active")
	}
	return nil
}
func (m *SessionManager) LatestQuotaParkValue() *PersistedQuotaPark { return m.LatestQuotaPark() }
func (m *SessionManager) ActiveGitContext() *types.GitContext       { return m.LatestGitContext() }
