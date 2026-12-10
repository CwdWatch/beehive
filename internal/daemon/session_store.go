package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// SessionHeader is the typed first record in a session JSONL file.
type SessionHeader struct {
	Version       *uint32             `json:"version,omitempty"`
	ID            string              `json:"id"`
	Timestamp     string              `json:"timestamp"`
	CWD           string              `json:"cwd"`
	ParentSession *string             `json:"parentSession,omitempty"`
	RLMDepth      *uint64             `json:"rlmDepth,omitempty"`
	Git           json.RawMessage     `json:"git,omitempty"`
	Rest          types.OrderedObject `json:"-"`
}

func (h *SessionHeader) UnmarshalJSON(data []byte) error {
	var fields types.OrderedObject
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for _, key := range []string{"id", "timestamp", "cwd"} {
		raw, ok := fields.Values[key]
		if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fmt.Errorf("session header missing or invalid %s", key)
		}
	}
	known := map[string]bool{"type": true, "version": true, "id": true, "timestamp": true, "cwd": true, "parentSession": true, "rlmDepth": true, "git": true}
	decode := func(key string, dst any) error {
		raw, ok := fields.Values[key]
		if !ok {
			return nil
		}
		return json.Unmarshal(raw, dst)
	}
	if err := decode("version", &h.Version); err != nil {
		return err
	}
	if err := decode("id", &h.ID); err != nil {
		return err
	}
	if err := decode("timestamp", &h.Timestamp); err != nil {
		return err
	}
	if err := decode("cwd", &h.CWD); err != nil {
		return err
	}
	if err := decode("parentSession", &h.ParentSession); err != nil {
		return err
	}
	if err := decode("rlmDepth", &h.RLMDepth); err != nil {
		return err
	}
	h.Git = nil
	if raw, ok := fields.Values["git"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		var git struct {
			RepoURL *string `json:"repoUrl,omitempty"`
			Commit  *string `json:"commit,omitempty"`
			Branch  *string `json:"branch,omitempty"`
		}
		var object types.OrderedObject
		if err := json.Unmarshal(raw, &object); err != nil {
			return err
		}
		for _, field := range []struct {
			key string
			dst **string
		}{{"repoUrl", &git.RepoURL}, {"commit", &git.Commit}, {"branch", &git.Branch}} {
			if value, ok := object.Values[field.key]; ok {
				if err := json.Unmarshal(value, field.dst); err != nil {
					return err
				}
			}
		}
		var err error
		h.Git, err = json.Marshal(git)
		if err != nil {
			return err
		}
	}
	h.Rest = types.NewOrderedObject()
	for _, key := range fields.Keys {
		if !known[key] {
			raw := fields.Values[key]
			if err := types.ValidateSerdeJSONNumbers(raw); err != nil {
				return err
			}
			value, err := types.NormalizeSerdeJSONValue(raw)
			if err != nil {
				return err
			}
			h.Rest.Set(key, value)
		}
	}
	return nil
}

func (h SessionHeader) MarshalJSON() ([]byte, error) {
	fields := types.NewOrderedObject()
	put := func(key string, value any) error {
		raw, err := json.Marshal(value)
		if err == nil {
			fields.Set(key, raw)
		}
		return err
	}
	if h.Version != nil {
		if err := put("version", h.Version); err != nil {
			return nil, err
		}
	}
	if err := put("id", h.ID); err != nil {
		return nil, err
	}
	if err := put("timestamp", h.Timestamp); err != nil {
		return nil, err
	}
	if err := put("cwd", h.CWD); err != nil {
		return nil, err
	}
	if h.ParentSession != nil {
		if err := put("parentSession", h.ParentSession); err != nil {
			return nil, err
		}
	}
	if h.RLMDepth != nil {
		if err := put("rlmDepth", h.RLMDepth); err != nil {
			return nil, err
		}
	}
	if len(h.Git) > 0 {
		fields.Set("git", h.Git)
	}
	for _, key := range h.Rest.Keys {
		if _, known := fields.Values[key]; !known {
			fields.Set(key, h.Rest.Values[key])
		}
	}
	return json.Marshal(fields)
}

// SessionStoreEntry is a persisted transcript or bookkeeping row.
type SessionStoreEntry struct {
	Type       string                     `json:"type"`
	ID         string                     `json:"id"`
	ParentID   *string                    `json:"parentId,omitempty"`
	Timestamp  string                     `json:"timestamp"`
	Fields     map[string]json.RawMessage `json:"-"`
	fieldOrder []string
}

func (e *SessionStoreEntry) UnmarshalJSON(data []byte) error {
	if err := types.ValidateSerdeJSONNumbers(data); err != nil {
		return err
	}
	var fields types.OrderedObject
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	decode := func(key string, dst any, required bool) error {
		raw, ok := fields.Values[key]
		if !ok {
			if required {
				return fmt.Errorf("session entry missing %s", key)
			}
			return nil
		}
		return json.Unmarshal(raw, dst)
	}
	if err := decode("type", &e.Type, true); err != nil {
		return err
	}
	if bytes.Equal(bytes.TrimSpace(fields.Values["id"]), []byte("null")) {
		return fmt.Errorf("session entry id must be a string")
	}
	if err := decode("id", &e.ID, true); err != nil {
		return err
	}
	if bytes.Equal(bytes.TrimSpace(fields.Values["timestamp"]), []byte("null")) {
		return fmt.Errorf("session entry timestamp must be a string")
	}
	if err := decode("timestamp", &e.Timestamp, true); err != nil {
		return err
	}
	if err := decode("parentId", &e.ParentID, false); err != nil {
		return err
	}
	e.Fields = make(map[string]json.RawMessage)
	e.fieldOrder = nil
	for _, key := range fields.Keys {
		switch key {
		case "type", "id", "timestamp", "parentId":
			continue
		}
		raw := fields.Values[key]
		value, err := types.NormalizeSerdeJSONValue(raw)
		if err != nil {
			return err
		}
		e.Fields[key] = value
		e.fieldOrder = append(e.fieldOrder, key)
	}
	return nil
}

// SessionFile is an append-only session history loaded from a JSONL file.
type SessionFile struct {
	published          atomic.Pointer[sessionFileSnapshot]
	detachedWindow     *SessionWindowView
	usageScan          *UsageScan
	Path               string
	Header             SessionHeader
	Entries            []SessionStoreEntry
	byID               map[string]int
	chain              []sessionChainLink
	LeafID             string
	leafCleared        bool
	pendingStart       int
	hasPending         bool
	pendingRewrite     bool
	childUsageRecovery ChildUsageRecovery
}

// OpenSessionFileWindowed loads the retained transcript and summary for stopped sessions.
func OpenSessionFileWindowed(path string) (*SessionFile, error) {
	window, err := core.OpenWindow(path)
	if err != nil {
		return nil, err
	}
	if window == nil {
		return OpenSessionFile(path)
	}
	header, ok := ReadSessionHeader(path)
	if !ok {
		return nil, fmt.Errorf("window has no session header")
	}
	store := &SessionFile{Path: path, Header: header, byID: make(map[string]int)}
	var storeWindowName, storeWindowState *string
	appendEntry := func(entry SessionStoreEntry) {
		store.appendIndexedEntry(entry)
		if entry.ID != "" {
			store.LeafID = entry.ID
		}
	}
	updateNameState := func(entry SessionStoreEntry) {
		if entry.Type == "session_info" {
			name := strings.TrimSpace(rawStringValue(entry.Fields["name"]))
			storeWindowName = nil
			if name != "" {
				storeWindowName = &name
			}
		}
		if entry.Type == "session_state" {
			status := rawStringValue(rawObject(entry.Fields["state"])["status"])
			if status == "hidden" || status == "sleep" {
				status = "archived"
			}
			storeWindowState = nil
			if status != "" {
				storeWindowState = &status
			}
		}
	}
	for _, line := range window.MetadataEntries() {
		var entry SessionStoreEntry
		if json.Unmarshal([]byte(line), &entry) != nil {
			return OpenSessionFile(path)
		}
		appendEntry(entry)
		updateNameState(entry)
	}
	retainedIDs := make(map[string]bool)
	for _, line := range window.RawEntries() {
		var entry SessionStoreEntry
		if json.Unmarshal([]byte(line), &entry) != nil {
			return OpenSessionFile(path)
		}
		retainedIDs[entry.ID] = true
		appendEntry(entry)
		updateNameState(entry)
	}
	foldChildUsageAttributions(store.Entries)
	store.LeafID = window.LeafID()
	settings := window.Context()
	view := SessionWindowView{LoadedEntries: len(store.Entries), RetainedIDs: retainedIDs, MessageCount: int(window.MessageCount()), CompactionCount: int(window.CompactionCount()), HasThinkingLevel: window.HasThinkingLevel(), HasServiceTier: window.HasServiceTier(), Model: settings.Model, BoundaryModel: window.BoundaryModel(), ThinkingLevel: settings.ThinkingLevel, Name: storeWindowName, State: storeWindowState, AnthropicWarningShown: window.AnthropicWarningShown()}
	if message := window.FirstUserMessage(); len(message) > 0 {
		if text := messageContentText(rawObject(message)["content"]); text != "" {
			view.FirstMessage = &text
		}
	}
	stats := window.OlderPathStats()
	view.OlderToolCalls = stats.ToolCalls
	view.DisplayRows = make(map[string]int, len(stats.DisplayRows))
	for role, count := range stats.DisplayRows {
		view.DisplayRows[role] = int(count)
	}
	view.OlderPathStats, _ = json.Marshal(stats)
	store.SetWindowView(view)
	return store, nil
}

// SessionEntry is the runtime view of a persisted session row used by state and usage folds.
type SessionEntry struct {
	Type   string
	ID     string
	Fields map[string]any
}

// SessionMessagesQuery slices the display transcript using start, limit, and a compiled role filter.
type SessionMessagesQuery struct {
	start    int64
	limit    int
	keepRole func(string) bool
}

// NewSessionMessagesQuery compiles the role-glob filter and clamps the wire limit to int range.
func NewSessionMessagesQuery(start int64, limit uint64, roles []string) (*SessionMessagesQuery, error) {
	keepRole, err := CompileRoleFilter(roles)
	if err != nil {
		return nil, err
	}
	maxInt := int(^uint(0) >> 1)
	if limit > uint64(maxInt) {
		maxInt = int(^uint(0) >> 1)
	} else {
		maxInt = int(limit)
	}
	return &SessionMessagesQuery{start: start, limit: maxInt, keepRole: keepRole}, nil
}

// Read returns the requested slice when the loaded session contains the necessary prefix.
func (q *SessionMessagesQuery) Read(store *SessionFile, runningCalls map[string]struct{}) *SessionMessages {
	if q == nil || store == nil {
		return nil
	}
	messages, needsPrefix := store.SessionMessagesWindowed(q.start, q.limit, q.keepRole, runningCalls)
	if needsPrefix {
		return nil
	}
	return messages
}

// ReadTranscript loads a stopped session and returns its requested transcript slice.
func (q *SessionMessagesQuery) ReadTranscript(transcripts *core.Transcripts, ref string) (*SessionMessages, error) {
	if q == nil {
		return nil, fmt.Errorf("session messages query is nil")
	}
	id := core.SessionIDFromRef(ref)
	header, err := transcripts.Header(context.Background(), id)
	if err != nil {
		return nil, err
	}
	lines, _, err := transcripts.Lines(context.Background(), id, 0)
	if err != nil {
		return nil, err
	}
	decoded, err := decodeSessionHeader([]byte(header))
	if err != nil {
		return nil, err
	}
	store := &SessionFile{Path: id, Header: decoded, byID: make(map[string]int)}
	for _, line := range lines {
		var entry SessionStoreEntry
		if json.Unmarshal([]byte(line), &entry) == nil && entry.Type != "" {
			store.appendIndexedEntry(entry)
			store.LeafID = entry.ID
		}
	}
	foldChildUsageAttributions(store.Entries)
	store.publishStoreState()
	messages := q.Read(store, nil)
	if messages == nil {
		return nil, fmt.Errorf("session history is unavailable")
	}
	return messages, nil
}

// runtimeEntries adapts ordered persisted entries to the broader daemon usage APIs.
func runtimeEntries(entries []SessionStoreEntry) []SessionEntry {
	out := make([]SessionEntry, len(entries))
	for i, entry := range entries {
		fields := make(map[string]any, len(entry.Fields))
		for key, raw := range entry.Fields {
			var value any
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if err := decoder.Decode(&value); err != nil {
				value = json.RawMessage(append([]byte(nil), raw...))
			}
			fields[key] = value
		}
		out[i] = SessionEntry{Type: entry.Type, ID: entry.ID, Fields: fields}
	}
	return out
}
