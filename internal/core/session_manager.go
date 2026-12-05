package core

import (
	"encoding/json"

	"github.com/csmoke66/beehive/internal/types"
)

type NewSessionOptions struct {
	ID            *string
	ParentSession *string
	RLMDepth      *uint64
}

type AppendOwnership uint8

const (
	SessionLeaseHeld AppendOwnership = iota
	Unleased
)

type BilledRowSink func(*BilledRow)

// SessionManager owns one session's append-only transcript and active-path indexes.
type SessionManager struct {
	sessionID           string
	sessionFile         *string
	sessionDir          string
	cwd                 string
	persist             bool
	flushed             bool
	hasAssistantEntry   bool
	appendOwnership     AppendOwnership
	fileEntries         []types.FileEntry
	window              *WindowedSessionStore
	byID                map[string]int
	labelsByID          map[string]string
	labelTimestampsByID map[string]string
	leafID              *string
	admittedUserRows    []string
	billedRowSink       BilledRowSink
}

type RefineTranscriptParts struct {
	Messages          []types.AgentMessage
	RefinementHistory []RefinementResult
}

type entryBase struct {
	id        string
	parentID  *string
	timestamp string
}

func makeSessionFileEntry(kind string, base entryBase, payload any) (types.FileEntry, error) {
	row := types.NewOrderedObject()
	set := func(key string, value any) error {
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		row.Set(key, data)
		return nil
	}
	if err := set("type", kind); err != nil {
		return types.FileEntry{}, err
	}
	if base.id != "" {
		if err := set("id", base.id); err != nil {
			return types.FileEntry{}, err
		}
	}
	if base.parentID != nil {
		if err := set("parentId", *base.parentID); err != nil {
			return types.FileEntry{}, err
		}
	}
	if base.timestamp != "" {
		if err := set("timestamp", base.timestamp); err != nil {
			return types.FileEntry{}, err
		}
	}
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return types.FileEntry{}, err
		}
		var fields types.OrderedObject
		if err = json.Unmarshal(data, &fields); err != nil {
			return types.FileEntry{}, err
		}
		for _, key := range fields.Keys {
			row.Set(key, fields.Values[key])
		}
	}
	encoded, err := json.Marshal(row)
	if err != nil {
		return types.FileEntry{}, err
	}
	var entry types.FileEntry
	if err = json.Unmarshal(encoded, &entry); err != nil {
		return types.FileEntry{}, err
	}
	return entry, nil
}
func serializeSessionEntry(entry types.FileEntry) string {
	data, err := json.Marshal(entry)
	if err != nil {
		panic(err)
	}
	return string(data)
}
func entryType(entry types.FileEntry) string { return entry.Type }
func (m *SessionManager) currentEntries() []types.FileEntry {
	if m.window != nil && !m.window.RetainedDetached() {
		return m.window.entries
	}
	return m.fileEntries
}
func (m *SessionManager) retainedEntries() []types.FileEntry { return m.currentEntries() }
func (m *SessionManager) getEntries() []types.FileEntry {
	if m.window != nil {
		panic("hydrate full session history before this operation")
	}
	return m.GetEntries()
}
func (m *SessionManager) getHeader() *types.SessionHeader {
	for _, entry := range m.currentEntries() {
		if entry.Type == "session" {
			data, _ := json.Marshal(entry.Fields)
			var header types.SessionHeader
			if json.Unmarshal(data, &header) == nil {
				return &header
			}
		}
	}
	return nil
}
func (m *SessionManager) getLeafID() *string {
	if m.leafID == nil {
		return nil
	}
	id := *m.leafID
	return &id
}
func (m *SessionManager) getEntryByID(id string) *types.FileEntry {
	if m.window != nil {
		panic("hydrate full session history before this operation")
	}
	if index, ok := m.byID[id]; ok && index >= 0 && index < len(m.fileEntries) {
		return &m.fileEntries[index]
	}
	entries := m.currentEntries()
	for i := range entries {
		if entries[i].ID == id {
			return &entries[i]
		}
	}
	return nil
}
func (m *SessionManager) setLeafID(id *string) {
	if m.window != nil {
		panic("hydrate full session history before this operation")
	}
	if id == nil {
		m.leafID = nil
		return
	}
	value := *id
	m.leafID = &value
}
func (m *SessionManager) nextBase() entryBase {
	id := GenerateID(m.byID)
	if m.window != nil {
		id = CreateSessionID()
	}
	var parent *string
	if m.leafID != nil {
		p := *m.leafID
		parent = &p
	}
	return entryBase{id: id, parentID: parent, timestamp: FormatISONow()}
}
func (m *SessionManager) appendEntry(entry types.FileEntry) error {
	wasAssistant, wasFlushed := m.hasAssistantEntry, m.flushed
	if entry.Type == "message" && entryRole(entry) == "assistant" {
		m.hasAssistantEntry = true
	}
	m.fileEntries = append(m.fileEntries, entry)
	index := len(m.fileEntries) - 1
	if err := m.persistEntry(index); err != nil {
		m.fileEntries = m.fileEntries[:index]
		m.hasAssistantEntry = wasAssistant
		m.flushed = wasFlushed
		return err
	}
	if m.billedRowSink != nil {
		if row := BilledFileEntry(mustMarshalEntry(entry)); row != nil {
			m.billedRowSink(row)
		}
	}
	if m.window != nil {
		m.window.AppendEntry(entry)
	}
	if entry.ID != "" {
		m.byID[entry.ID] = index
		id := entry.ID
		m.leafID = &id
	}
	return nil
}
func entryRole(entry types.FileEntry) string {
	var msg struct {
		Role string `json:"role"`
	}
	_ = json.Unmarshal(entry.Fields.Values["message"], &msg)
	return msg.Role
}
func mustMarshalEntry(entry types.FileEntry) json.RawMessage {
	data, _ := json.Marshal(entry)
	return data
}
func rawString(fields map[string]json.RawMessage, key string) string {
	var value string
	_ = json.Unmarshal(fields[key], &value)
	return value
}
func (m *SessionManager) SessionFile() string {
	if m.sessionFile == nil {
		return ""
	}
	return *m.sessionFile
}
func (m *SessionManager) sessionFilePath() *string {
	if m.sessionFile == nil {
		return nil
	}
	path := *m.sessionFile
	return &path
}
