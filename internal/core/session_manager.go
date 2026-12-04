package core

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"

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
		return "{}"
	}
	return string(data)
}
func entryType(entry types.FileEntry) string { return entry.Type }
func (m *SessionManager) currentEntries() []types.FileEntry {
	if m.window != nil {
		return m.window.entries
	}
	return m.fileEntries
}
func (m *SessionManager) retainedEntries() []types.FileEntry { return m.currentEntries() }
func (m *SessionManager) getEntries() []types.FileEntry      { return m.currentEntries() }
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
		m.window.appendEntry(entry)
	}
	if entry.ID != "" {
		m.byID[entry.ID] = index
		m.setLeafID(&entry.ID)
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
func (m *SessionManager) persistEntry(index int) error {
	if !m.persist || m.sessionFile == nil {
		return nil
	}
	entry := m.fileEntries[index]
	stateOrInfo := entry.Type == "session_state" || entry.Type == "session_info"
	if !m.hasAssistantEntry && !stateOrInfo {
		m.flushed = false
		return nil
	}
	_, statErr := os.Stat(*m.sessionFile)
	fileExists := statErr == nil
	if m.window == nil && (!m.flushed || !fileExists) {
		if err := m.tryRewriteFile(); err != nil {
			return err
		}
		m.flushed = true
		return nil
	}
	line := append([]byte(serializeSessionEntry(entry)), '\n')
	return AppendCached(*m.sessionFile, line, m.appendOwnership)
}
func (m *SessionManager) tryRewriteFile() error {
	if m.window != nil {
		return errors.New("hydrate full session history before rewriting")
	}
	if m.sessionFile == nil || !m.persist {
		return nil
	}
	var b strings.Builder
	for i, entry := range m.fileEntries {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(serializeSessionEntry(entry))
	}
	b.WriteByte('\n')
	if data, err := os.ReadFile(*m.sessionFile); err == nil && len(strings.Fields(string(data))) > len(m.fileEntries) {
		if err = BackupSessionFile(*m.sessionFile); err != nil {
			return err
		}
	}
	return AtomicWrite(*m.sessionFile, []byte(b.String()))
}
func (m *SessionManager) rewriteFile() {
	if err := m.tryRewriteFile(); err != nil {
		slog.Error("session rewrite failed", "error", err)
	}
}
func (m *SessionManager) buildIndex() {
	m.byID = make(map[string]int)
	m.labelsByID = make(map[string]string)
	m.labelTimestampsByID = make(map[string]string)
	m.leafID = nil
	for index, entry := range m.fileEntries {
		if entry.Type == "session" {
			continue
		}
		if entry.ID != "" {
			m.byID[entry.ID] = index
			m.setLeafID(&entry.ID)
		}
		if entry.Type == "label" {
			target := rawString(entry.Fields.Values, "targetId")
			label := rawString(entry.Fields.Values, "label")
			if label != "" {
				m.labelsByID[target] = label
				m.labelTimestampsByID[target] = entry.Timestamp
			} else {
				delete(m.labelsByID, target)
				delete(m.labelTimestampsByID, target)
			}
		}
	}
}
func rawString(fields map[string]json.RawMessage, key string) string {
	var value string
	_ = json.Unmarshal(fields[key], &value)
	return value
}
func (m *SessionManager) refreshHasAssistantEntry(entries []types.FileEntry) {
	m.hasAssistantEntry = false
	for _, entry := range entries {
		if entry.Type == "message" && entryRole(entry) == "assistant" {
			m.hasAssistantEntry = true
			return
		}
	}
}
func (m *SessionManager) flushNow() error {
	if !m.persist || m.sessionFile == nil {
		return nil
	}
	if m.flushed {
		if _, err := os.Stat(*m.sessionFile); err == nil {
			return nil
		}
	}
	if err := m.tryRewriteFile(); err != nil {
		return err
	}
	m.flushed = true
	return nil
}
func (m *SessionManager) isPersisted() bool              { return m.persist }
func (m *SessionManager) onBilledRow(sink BilledRowSink) { m.billedRowSink = sink }

func nonemptyLineCount(data []byte) int {
	count := 0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count
}
