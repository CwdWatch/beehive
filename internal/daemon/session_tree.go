package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"

	"fmt"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
	"strings"
)

// LabelState is the latest active label per entry ID.
type LabelState struct {
	Labels     map[string]string
	Timestamps map[string]string
}

// NewLabelState folds entries in file order; the last label wins and null clears it.
func NewLabelState(entries []SessionStoreEntry) LabelState {
	s := LabelState{Labels: make(map[string]string), Timestamps: make(map[string]string)}
	for _, e := range entries {
		s.Record(e)
	}
	return s
}

// Record folds one label entry into the active label state.
func (s *LabelState) Record(e SessionStoreEntry) {
	if s.Labels == nil {
		s.Labels = make(map[string]string)
	}
	if s.Timestamps == nil {
		s.Timestamps = make(map[string]string)
	}
	if e.Type != "label" {
		return
	}
	var targetValue *string
	if err := json.Unmarshal(e.Fields["targetId"], &targetValue); err != nil || targetValue == nil {
		return
	}
	target := *targetValue
	var label *string
	if raw, ok := e.Fields["label"]; ok && string(raw) != "null" {
		var x string
		if json.Unmarshal(raw, &x) == nil {
			label = &x
		}
	}
	if label == nil {
		delete(s.Labels, target)
		delete(s.Timestamps, target)
		return
	}
	s.Labels[target] = *label
	s.Timestamps[target] = e.Timestamp
}

func entryJSON(e SessionStoreEntry) json.RawMessage { b, _ := json.Marshal(e); return b }

// FlatTree returns every entry in file order, with the active label attached to its target.
func (s *SessionFile) FlatTree() []json.RawMessage {
	labels := NewLabelState(s.Entries)
	out := make([]json.RawMessage, 0, len(s.Entries))
	for _, e := range s.Entries {
		entry := entryJSON(e)
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(entry, &fields)
		var id string
		_ = json.Unmarshal(fields["id"], &id)
		node := map[string]json.RawMessage{"entry": entry}
		if label, ok := labels.Labels[id]; ok {
			node["label"], _ = json.Marshal(label)
			node["labelTimestamp"], _ = json.Marshal(labels.Timestamps[id])
		}
		b, _ := json.Marshal(node)
		out = append(out, b)
	}
	return out
}

func messageText(message json.RawMessage) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(message, &m) != nil {
		return ""
	}
	var content any
	if json.Unmarshal(m["content"], &content) != nil {
		return ""
	}
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var b strings.Builder
		for _, item := range v {
			block, ok := item.(map[string]any)
			if !ok || block["type"] != "text" {
				continue
			}
			text, ok := block["text"].(string)
			if ok {
				b.WriteString(text)
			}
		}
		return b.String()
	}
	return ""
}

// UserMessagesForForking returns nonempty user message text with durable entry IDs.
func (s *SessionFile) UserMessagesForForking() []json.RawMessage {
	out := []json.RawMessage{}
	for _, e := range s.Entries {
		if e.Type != "message" {
			continue
		}
		raw := e.Fields["message"]
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		var role string
		_ = json.Unmarshal(m["role"], &role)
		text := messageText(raw)
		if role != "user" || text == "" {
			continue
		}
		b, _ := json.Marshal(map[string]string{"entryId": e.ID, "text": text})
		out = append(out, b)
	}
	return out
}

// UserEntryText returns text when entry is a user message, including an empty string for an empty message.
func UserEntryText(e SessionStoreEntry) (string, bool) {
	if e.Type != "message" {
		return "", false
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(e.Fields["message"], &m) != nil {
		return "", false
	}
	var role string
	_ = json.Unmarshal(m["role"], &role)
	if role != "user" {
		return "", false
	}
	return messageText(e.Fields["message"]), true
}

func (s *SessionFile) rebuildIndex() {
	s.byID, s.chain = indexSessionEntries(s.Entries)
	s.LeafID = ""
	s.leafCleared = false
	if len(s.Entries) > 0 {
		s.LeafID = s.Entries[len(s.Entries)-1].ID
	}
}

// BranchTo moves the append leaf to an existing row; nil clears the leaf.
func (s *SessionFile) BranchTo(id *string) error {
	if id == nil {
		s.LeafID = ""
		s.leafCleared = true
		s.publishStoreState()
		return nil
	}
	if _, ok := s.Entry(*id); !ok {
		return fmt.Errorf("Entry %s not found", *id)
	}
	s.LeafID = *id
	s.leafCleared = false
	s.publishStoreState()
	return nil
}

// AppendBranchSummary branches to fromID and appends a summary row.
func (s *SessionFile) AppendBranchSummary(fromID *string, summary string, details json.RawMessage, fromHook *bool, usage json.RawMessage, provider, modelID string) (string, error) {
	if err := s.BranchTo(fromID); err != nil {
		return "", err
	}
	from := "root"
	if fromID != nil {
		from = *fromID
	}
	if len(details) == 0 {
		details = json.RawMessage("null")
	}
	fields := map[string]json.RawMessage{}
	fields["fromId"], _ = json.Marshal(from)
	fields["summary"], _ = json.Marshal(summary)
	fields["details"] = details
	if fromHook != nil {
		fields["fromHook"], _ = json.Marshal(*fromHook)
	}
	if len(usage) > 0 {
		fields["usage"] = usage
	}
	if provider != "" || modelID != "" {
		fields["provider"], _ = json.Marshal(provider)
		fields["modelId"], _ = json.Marshal(modelID)
	}
	return s.PersistEntry("branch_summary", fields, NowISO())
}

// AppendLabelChange records or clears a label for an existing entry.
func (s *SessionFile) AppendLabelChange(targetID string, label *string) (string, error) {
	if _, ok := s.Entry(targetID); !ok {
		return "", fmt.Errorf("Entry %s not found", targetID)
	}
	fields := map[string]json.RawMessage{}
	fields["targetId"], _ = json.Marshal(targetID)
	if label == nil {
		fields["label"] = json.RawMessage("null")
	} else {
		fields["label"], _ = json.Marshal(*label)
	}
	return s.persistEntryOrdered("label", fields, []string{"targetId", "label"}, NowISO())
}

func (s *SessionFile) branchPath(leafID string) ([]SessionStoreEntry, bool) {
	var path []SessionStoreEntry
	seen := map[string]bool{}
	current, ok := s.Entry(leafID)
	for ok {
		if seen[current.ID] {
			break
		}
		seen[current.ID] = true
		path = append(path, current)
		if current.ParentID == nil {
			break
		}
		current, ok = s.Entry(*current.ParentID)
	}
	for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
		path[i], path[j] = path[j], path[i]
	}
	return path, len(path) > 0
}

// BranchPath returns the root-to-leaf branch, or false if the leaf is unknown.
func (s *SessionFile) BranchPath(leafID string) ([]SessionStoreEntry, bool) {
	return s.branchPath(leafID)
}

// ReplaceWithBranch replaces in-memory rows with a root-to-leaf path and carries active labels.
func (s *SessionFile) ReplaceWithBranch(leafID *string) error {
	var path []SessionStoreEntry
	if leafID != nil {
		var ok bool
		path, ok = s.branchPath(*leafID)
		if !ok {
			return fmt.Errorf("Entry %s not found", *leafID)
		}
	}
	labels := NewLabelState(s.Entries)
	if s.Path != "" {
		s.hasPending, s.pendingRewrite, s.pendingStart = true, true, 0
	}
	kept := path[:0]
	for _, e := range path {
		if e.Type != "label" {
			kept = append(kept, e)
		}
	}
	s.Entries = append([]SessionStoreEntry(nil), kept...)
	s.rebuildIndex()
	var parent *string
	if len(kept) > 0 {
		value := kept[len(kept)-1].ID
		parent = &value
	}
	for _, e := range kept {
		if label, ok := labels.Labels[e.ID]; ok {
			fields := map[string]json.RawMessage{}
			fields["targetId"], _ = json.Marshal(e.ID)
			fields["label"], _ = json.Marshal(label)
			id := newSessionStoreEntryID(s.byID)
			ts, ok := labels.Timestamps[e.ID]
			if !ok {
				ts = NowISO()
			}
			row := SessionStoreEntry{Type: "label", ID: id, ParentID: parent, Timestamp: ts, Fields: fields, fieldOrder: []string{"targetId", "label"}}
			s.appendIndexedEntry(row)
			s.LeafID = id
			parent = &id
		}
	}
	s.publishStoreState()
	return nil
}

// FileEntries returns all rows decoded into the shared typed file-entry representation.
// Unknown entry kinds are represented by types.FileEntry's unknown variant.
func (s *SessionFile) FileEntries() []types.FileEntry {
	out := make([]types.FileEntry, 0, len(s.Entries))
	for _, entry := range s.Entries {
		if converted, ok := EntryAsFileEntry(entry); ok {
			out = append(out, converted)
		}
	}
	return out
}

// BranchFileEntries returns the active root-to-leaf branch as typed entries.
func (s *SessionFile) BranchFileEntries() []types.FileEntry {
	branch := s.Branch()
	out := make([]types.FileEntry, 0, len(branch))
	for _, entry := range branch {
		if converted, ok := EntryAsFileEntry(entry); ok {
			out = append(out, converted)
		}
	}
	return out
}

// EntryAsFileEntry converts a session row to its wire type, returning false on an invalid shape.
func EntryAsFileEntry(entry SessionStoreEntry) (types.FileEntry, bool) {
	var converted types.FileEntry
	data, err := json.Marshal(entry)
	if err != nil {
		return converted, false
	}
	if err = json.Unmarshal(data, &converted); err != nil {
		return converted, false
	}
	return converted, true
}

// EntryJSON exposes the serialized session-entry envelope used by tree and label responses.
func EntryJSON(entry SessionStoreEntry) json.RawMessage {
	data, _ := json.Marshal(entry)
	if len(data) == 0 {
		return json.RawMessage("null")
	}
	return data
}

func newBranchedSessionID() string { return newSessionID() }

// CreateBranchedFile writes a fork containing the root-to-leaf path and carried labels.
func (s *SessionFile) CreateBranchedFile(leafID, sessionDir string) (*SessionFile, error) {
	path, ok := s.branchPath(leafID)
	if !ok {
		return nil, fmt.Errorf("Entry %s not found", leafID)
	}
	path = append([]SessionStoreEntry(nil), path...)
	pathWithoutLabels := make([]SessionStoreEntry, 0, len(path))
	ids := make([]string, 0, len(path))
	for _, entry := range path {
		if entry.Type != "label" {
			pathWithoutLabels = append(pathWithoutLabels, entry)
			ids = append(ids, entry.ID)
		}
	}
	labels := NewLabelState(s.Entries)
	depth := uint64(0)
	if s.Header.RLMDepth != nil {
		depth = *s.Header.RLMDepth
	}
	var source *string
	if s.Path != "" {
		source = &s.Path
	}
	forked := NewSessionFile(s.Header.CWD, source, uint32(depth))
	forked.Path = filepath.Join(sessionDir, SessionFileName(forked.Header.ID))
	if git := core.CaptureGitContext(s.Header.CWD); git != nil {
		forked.Header.Git, _ = json.Marshal(git)
	}
	for _, entry := range pathWithoutLabels {
		forked.appendIndexedEntry(entry)
		forked.LeafID = entry.ID
	}
	var parent *string
	if len(pathWithoutLabels) > 0 {
		value := pathWithoutLabels[len(pathWithoutLabels)-1].ID
		parent = &value
	}
	for _, targetID := range ids {
		label, exists := labels.Labels[targetID]
		if !exists {
			continue
		}
		fields := map[string]json.RawMessage{}
		fields["targetId"], _ = json.Marshal(targetID)
		fields["label"], _ = json.Marshal(label)
		id := newSessionStoreEntryID(forked.byID)
		timestamp, ok := labels.Timestamps[targetID]
		if !ok {
			timestamp = NowISO()
		}
		entry := SessionStoreEntry{Type: "label", ID: id, ParentID: parent, Timestamp: timestamp, Fields: fields, fieldOrder: []string{"targetId", "label"}}
		forked.appendIndexedEntry(entry)
		forked.LeafID = id
		parent = &id
	}
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		return nil, err
	}
	if err := transcripts.RegisterSessionDir(context.Background(), forked.SessionID(), sessionDir); err != nil {
		return nil, err
	}
	if err := forked.Rewrite(); err != nil {
		return nil, fmt.Errorf("write forked session file: %w", err)
	}
	return forked, nil
}
