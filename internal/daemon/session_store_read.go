package daemon

import (
	"context"

	"bytes"
	"encoding/json"
	"errors"
	"github.com/csmoke66/beehive/internal/core"
	"io"
	"os"
	"strings"

	"github.com/google/uuid"
)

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
	store, err := core.DefaultTranscripts()
	if err != nil {
		return SessionHeader{}, false
	}
	line, err := store.Header(context.Background(), core.SessionIDFromRef(path))
	if err != nil {
		return SessionHeader{}, false
	}
	h, err := decodeSessionHeader([]byte(line))
	return h, err == nil
}

const SessionListHeaderReadMaxBytes = 512

func parseSessionHeaderLine(line string) (SessionHeader, bool) {
	header, err := decodeSessionHeader([]byte(strings.TrimSpace(line)))
	return header, err == nil
}

func readFirstLineBounded(path string, maxBytes int) ([]byte, bool) {
	file, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer file.Close()
	return readFirstLineBoundedFrom(file, maxBytes)
}

func readFirstLineBoundedFrom(reader io.Reader, maxBytes int) ([]byte, bool) {
	if maxBytes < 0 {
		return nil, false
	}
	buf := make([]byte, maxBytes+1)
	filled := 0
	for filled < len(buf) {
		n, err := reader.Read(buf[filled:])
		if n > 0 {
			part := buf[filled : filled+n]
			if i := bytes.IndexByte(part, '\n'); i >= 0 {
				if filled+i > maxBytes {
					return nil, false
				}
				return stripLineReturn(buf[:filled+i]), true
			}
			filled += n
		}
		if err != nil {
			if err == io.EOF && filled > 0 && filled <= maxBytes {
				return stripLineReturn(buf[:filled]), true
			}
			return nil, false
		}
	}
	return nil, false
}

func stripLineReturn(line []byte) []byte {
	line = bytes.TrimSuffix(line, []byte{'\r'})
	return append([]byte(nil), line...)
}

func newSessionID() string {
	id, err := uuid.NewV7()
	if err == nil {
		return id.String()
	}
	return newSessionStoreEntryID(nil)
}

// ReadSessionHeaderBounded reads a header only if the complete first line is <=512 bytes.
func ReadSessionHeaderBounded(path string) (SessionHeader, bool) { return ReadSessionHeader(path) }

// IsValidSessionFile reports whether the first line is a bounded session header.
func IsValidSessionFile(path string) bool { _, ok := ReadSessionHeaderBounded(path); return ok }

// OpenSessionFile loads valid entry rows, skipping malformed rows like the TS loader.
func OpenSessionFile(path string) (*SessionFile, error) {
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		return nil, err
	}
	return OpenSessionTranscript(transcripts, path)
}

// OpenSessionTranscript loads a session from the supplied transcript store.
func OpenSessionTranscript(transcripts *core.Transcripts, ref string) (*SessionFile, error) {
	id := core.SessionIDFromRef(ref)
	headerLine, err := transcripts.Header(context.Background(), id)
	if err != nil {
		return nil, err
	}
	header, err := decodeSessionHeader([]byte(headerLine))
	if err != nil {
		return nil, err
	}
	lines, _, err := transcripts.Lines(context.Background(), id, 0)
	if err != nil {
		return nil, err
	}
	store := &SessionFile{Path: id, Header: header, byID: make(map[string]int), bulkLoading: true}
	for _, line := range lines {
		var entry SessionStoreEntry
		if json.Unmarshal([]byte(line), &entry) == nil && entry.Type != "" {
			store.appendIndexedEntry(entry)
			store.LeafID = entry.ID
		}
	}
	store.bulkLoading = false
	foldChildUsageAttributions(store.Entries)
	store.publishStoreState()
	return store, nil
}

// mergeWindowTail retains rows appended after the window was loaded but absent from disk.
func (s *SessionFile) mergeWindowTail(tail []SessionStoreEntry) {
	for _, entry := range tail {
		if _, exists := s.byID[entry.ID]; !exists {
			s.appendIndexedEntry(entry)
		}
	}
}

// SessionPath returns the durable session identifier.
func SessionPath(dir, id string) string { return core.SessionIDFromRef(id) }

// NewSessionFile constructs an empty session store with the same header defaults
// used for a newly created persisted session.
func NewSessionFile(cwd string, parentSession *string, rlmDepth uint32) *SessionFile {
	now := NowISO()
	version := uint32(3)
	depth := uint64(rlmDepth)
	store := &SessionFile{
		Header: SessionHeader{
			Version:       &version,
			ID:            newSessionID(),
			Timestamp:     now,
			CWD:           cwd,
			ParentSession: parentSession,
			RLMDepth:      &depth,
		},
		byID: make(map[string]int),
	}
	store.publishStoreState()
	return store
}
