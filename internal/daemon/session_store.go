package daemon

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// SessionHeader is the typed first record in a session JSONL file.
type SessionHeader struct {
	Version       *uint32         `json:"version,omitempty"`
	ID            string          `json:"id"`
	Timestamp     string          `json:"timestamp"`
	CWD           string          `json:"cwd"`
	ParentSession *string         `json:"parentSession,omitempty"`
	RLMDepth      *uint64         `json:"rlmDepth,omitempty"`
	Git           json.RawMessage `json:"git,omitempty"`
}

// SessionEntry is a persisted transcript or bookkeeping row.
type SessionEntry struct {
	Type      string                     `json:"type"`
	ID        string                     `json:"id"`
	ParentID  *string                    `json:"parentId,omitempty"`
	Timestamp string                     `json:"timestamp"`
	Fields    map[string]json.RawMessage `json:"-"`
}

// SessionFile is an append-only session history loaded from a JSONL file.
type SessionFile struct {
	Path    string
	Header  SessionHeader
	Entries []SessionEntry
	byID    map[string]int
	LeafID  string
}

// SessionFileName returns the canonical session file name.
func SessionFileName(id string) string { return id + ".jsonl" }

func sessionFileName(id string) string { return SessionFileName(id) }

// ParseSessionEntries decodes valid, nonblank JSON lines and skips malformed lines.
func ParseSessionEntries(content string) []json.RawMessage {
	var out []json.RawMessage
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var v json.RawMessage
		if json.Unmarshal([]byte(line), &v) == nil {
			out = append(out, v)
		}
	}
	return out
}

func decodeSessionHeader(line []byte) (SessionHeader, error) {
	var h SessionHeader
	var tag struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(line, &tag); err != nil {
		return h, err
	}
	if tag.Type != "session" {
		return h, errors.New("missing session header")
	}
	err := json.Unmarshal(line, &h)
	if err == nil && (h.ID == "" || h.ID == "." || h.ID == ".." || strings.ContainsAny(h.ID, "/\\:")) {
		err = errors.New("invalid session id")
	}
	return h, err
}

// ReadSessionHeader reads and parses the first line of a session file.
func ReadSessionHeader(path string) (SessionHeader, bool) {
	f, err := os.Open(path)
	if err != nil {
		return SessionHeader{}, false
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadBytes('\n')
	if err != nil && !(err == io.EOF && len(line) > 0) {
		return SessionHeader{}, false
	}
	h, err := decodeSessionHeader(bytes.TrimSuffix(line, []byte{'\r', '\n'}))
	return h, err == nil
}

// ReadSessionHeaderBounded reads a header only if the complete first line is <=512 bytes.
func ReadSessionHeaderBounded(path string) (SessionHeader, bool) {
	f, err := os.Open(path)
	if err != nil {
		return SessionHeader{}, false
	}
	defer f.Close()
	line, err := bufio.NewReader(io.LimitReader(f, 513)).ReadBytes('\n')
	if len(line) > 513 || (err != nil && err != io.EOF) || len(line) == 513 && line[len(line)-1] != '\n' || len(line) > 512 && line[len(line)-1] != '\n' {
		return SessionHeader{}, false
	}
	if len(line) > 0 && line[len(line)-1] == '\n' {
		line = line[:len(line)-1]
	}
	line = bytes.TrimSuffix(line, []byte{'\r'})
	h, err := decodeSessionHeader(line)
	return h, err == nil
}

// IsValidSessionFile reports whether the first line is a bounded session header.
func IsValidSessionFile(path string) bool { _, ok := ReadSessionHeaderBounded(path); return ok }

// OpenSessionFile loads valid entry rows, skipping malformed rows like the TS loader.
func OpenSessionFile(path string) (*SessionFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read session file %s: %w", path, err)
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 64*1024), 64*1024*1024)
	var header SessionHeader
	found := false
	store := &SessionFile{Path: path, byID: make(map[string]int)}
	for s.Scan() {
		line := bytes.TrimSpace(s.Bytes())
		if len(line) == 0 {
			continue
		}
		if !found {
			header, err = decodeSessionHeader(line)
			if err != nil {
				return nil, fmt.Errorf("invalid session header in %s: %w", path, err)
			}
			found = true
			store.Header = header
			continue
		}
		var raw map[string]json.RawMessage
		if json.Unmarshal(line, &raw) != nil {
			continue
		}
		var e SessionEntry
		if json.Unmarshal(line, &e) != nil || e.ID == "" || e.Type == "" {
			continue
		}
		delete(raw, "type")
		delete(raw, "id")
		delete(raw, "parentId")
		delete(raw, "timestamp")
		e.Fields = raw
		store.byID[e.ID] = len(store.Entries)
		store.LeafID = e.ID
		store.Entries = append(store.Entries, e)
	}
	if err := s.Err(); err != nil {
		return nil, fmt.Errorf("read session file %s: %w", path, err)
	}
	if !found {
		return nil, fmt.Errorf("empty session file %s", path)
	}
	foldChildUsageAttributions(store.Entries)
	return store, nil
}

// SessionPath returns a session JSONL path under dir.
func SessionPath(dir, id string) string { return filepath.Join(dir, SessionFileName(id)) }

// MarshalJSON preserves the flattened session-entry envelope.
func (e SessionEntry) MarshalJSON() ([]byte, error) {
	out := make(map[string]json.RawMessage, len(e.Fields)+4)
	for k, v := range e.Fields {
		out[k] = v
	}
	for key, value := range map[string]any{"type": e.Type, "id": e.ID, "timestamp": e.Timestamp} {
		b, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		out[key] = b
	}
	if e.ParentID != nil {
		b, _ := json.Marshal(*e.ParentID)
		out["parentId"] = b
	}
	return json.Marshal(out)
}

// SessionHeaderLine encodes a session header with its discriminating type tag.
func SessionHeaderLine(h SessionHeader) ([]byte, error) {
	b, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(b, &fields); err != nil {
		return nil, err
	}
	tag, _ := json.Marshal("session")
	fields["type"] = tag
	return json.Marshal(struct {
		Type          string          `json:"type"`
		Version       *uint32         `json:"version,omitempty"`
		ID            string          `json:"id"`
		Timestamp     string          `json:"timestamp"`
		CWD           string          `json:"cwd"`
		ParentSession *string         `json:"parentSession,omitempty"`
		RLMDepth      *uint64         `json:"rlmDepth,omitempty"`
		Git           json.RawMessage `json:"git,omitempty"`
	}{"session", h.Version, h.ID, h.Timestamp, h.CWD, h.ParentSession, h.RLMDepth, h.Git})
}

// AppendEntry adds an in-memory row to the active parent chain.
func (s *SessionFile) AppendEntry(kind string, fields map[string]json.RawMessage, timestamp string) string {
	id := newSessionEntryID(s.byID)
	var parent *string
	if s.LeafID != "" {
		p := s.LeafID
		parent = &p
	}
	e := SessionEntry{Type: kind, ID: id, ParentID: parent, Timestamp: timestamp, Fields: fields}
	s.byID[id] = len(s.Entries)
	s.Entries = append(s.Entries, e)
	s.LeafID = id
	return id
}

// AppendMessage appends a message envelope to the in-memory store.
func (s *SessionFile) AppendMessage(message json.RawMessage, timestamp string) string {
	return s.AppendEntry("message", map[string]json.RawMessage{"message": message}, timestamp)
}

// newSessionEntryID produces an unused short entry identifier.
func newSessionEntryID(used map[string]int) string {
	for i := 0; i < 100; i++ {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			continue
		}
		id := hex.EncodeToString(b[:])
		if _, ok := used[id]; !ok {
			return id
		}
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "0000000000000000"
	}
	return hex.EncodeToString(b[:])
}

// PersistEntry appends and syncs one new row before linking it into the store.
func (s *SessionFile) PersistEntry(kind string, fields map[string]json.RawMessage, timestamp string) (string, error) {
	id := newSessionEntryID(s.byID)
	var parent *string
	if s.LeafID != "" {
		p := s.LeafID
		parent = &p
	}
	e := SessionEntry{Type: kind, ID: id, ParentID: parent, Timestamp: timestamp, Fields: fields}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0700); err != nil {
		return "", fmt.Errorf("create session directory: %w", err)
	}
	f, err := os.OpenFile(s.Path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		if !os.IsNotExist(err) {
			return "", fmt.Errorf("append session: %w", err)
		}
		if err = s.Rewrite(); err != nil {
			return "", err
		}
		f, err = os.OpenFile(s.Path, os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			return "", err
		}
	}
	b, err := json.Marshal(e)
	if err == nil {
		b = append(b, '\n')
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return "", fmt.Errorf("persist session entry: %w", err)
	}
	if closeErr != nil {
		return "", closeErr
	}
	s.byID[id] = len(s.Entries)
	s.Entries = append(s.Entries, e)
	s.LeafID = id
	return id, nil
}

// Rewrite atomically writes the session header and all loaded rows.
func (s *SessionFile) Rewrite() error {
	if err := os.MkdirAll(filepath.Dir(s.Path), 0700); err != nil {
		return err
	}
	tmp := s.Path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h, err := SessionHeaderLine(s.Header)
	if err == nil {
		_, err = f.Write(append(h, '\n'))
	}
	for _, e := range s.Entries {
		if err != nil {
			break
		}
		var b []byte
		b, err = json.Marshal(e)
		if err == nil {
			_, err = f.Write(append(b, '\n'))
		}
	}
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err == nil {
		err = ce
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write session: %w", err)
	}
	if err = os.Rename(tmp, s.Path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replace session: %w", err)
	}
	return nil
}

// Branch returns the active ancestry in oldest-first order.
func (s *SessionFile) Branch() []SessionEntry {
	chain := make([]SessionEntry, 0, len(s.Entries))
	id := s.LeafID
	for id != "" {
		i, ok := s.byID[id]
		if !ok {
			break
		}
		row := s.Entries[i]
		chain = append(chain, row)
		if row.ParentID == nil {
			break
		}
		id = *row.ParentID
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}

// Messages returns message payloads on the active ancestry.
func (s *SessionFile) Messages() []json.RawMessage {
	var out []json.RawMessage
	for _, e := range s.Branch() {
		if e.Type == "message" {
			if msg, ok := e.Fields["message"]; ok {
				out = append(out, msg)
			}
		}
	}
	return out
}

// Entry finds a row by id.
func (s *SessionFile) Entry(id string) (SessionEntry, bool) {
	i, ok := s.byID[id]
	if !ok {
		return SessionEntry{}, false
	}
	return s.Entries[i], true
}

// foldChildUsageAttributions applies the newest attribution aggregate to its assistant row.
func foldChildUsageAttributions(entries []SessionEntry) {
	targets := make(map[string]int)
	for i, e := range entries {
		if e.Type != "message" {
			continue
		}
		var m struct {
			Role string `json:"role"`
		}
		_ = json.Unmarshal(e.Fields["message"], &m)
		if m.Role == "assistant" {
			targets[e.ID] = i
		}
	}
	for _, e := range entries {
		if e.Type != "child_usage_attributed" {
			continue
		}
		var a struct {
			TargetID  string          `json:"targetId"`
			Aggregate json.RawMessage `json:"aggregateUsage"`
		}
		if json.Unmarshal(marshalRawMap(e.Fields), &a) != nil || len(a.Aggregate) == 0 || a.Aggregate[0] != '{' {
			continue
		}
		i, ok := targets[a.TargetID]
		if !ok {
			continue
		}
		var msg map[string]json.RawMessage
		if json.Unmarshal(entries[i].Fields["message"], &msg) != nil {
			continue
		}
		msg["usage"] = a.Aggregate
		b, err := json.Marshal(msg)
		if err == nil {
			entries[i].Fields["message"] = b
		}
	}
}

func marshalRawMap(value map[string]json.RawMessage) []byte { b, _ := json.Marshal(value); return b }
