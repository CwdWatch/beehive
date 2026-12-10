package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/core"
)

type legacyInboxState struct {
	Messages []core.InboxMessage
	NextID   uint64
}

type legacyInbox struct {
	journal    string
	state      legacyInboxState
	persistErr string
	readable   bool
}

// readLegacySessionInbox reads the last unread messages without modifying the legacy journal.
func readLegacySessionInbox(dir string) ([]core.InboxMessage, error) {
	inbox := &legacyInbox{journal: filepath.Join(dir, core.InboxJournalFile), readable: true}
	inbox.replay()
	if !inbox.readable {
		return nil, fmt.Errorf("legacy inbox journal %s is unreadable", inbox.journal)
	}
	return inbox.state.Messages, nil
}

func (s *legacyInbox) replay() {
	b, err := os.ReadFile(s.journal)
	if err != nil {
		if !os.IsNotExist(err) {
			s.persistErr = s.journal + ": " + err.Error()
			s.readable = false
		}
		return
	}
	for _, line := range bytes.Split(b, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if !utf8.Valid(line) {
			s.readable = false
			continue
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(line, &fields) != nil {
			s.readable = false
			continue
		}
		var kind string
		if json.Unmarshal(fields["kind"], &kind) != nil {
			s.readable = false
			continue
		}
		required := []string{}
		switch kind {
		case "message":
			required = []string{"id", "class", "arrivedAtMs", "text"}
		case "withdrawn":
			required = []string{"id"}
		case "read":
			required = []string{"ids"}
		case "counter":
			required = []string{"nextId"}
		case "drained":
		default:
			s.readable = false
			continue
		}
		valid := true
		for _, field := range required {
			if len(fields[field]) == 0 || string(fields[field]) == "null" {
				valid = false
			}
		}
		if !valid {
			s.readable = false
			continue
		}
		if kind == "read" {
			var ids []json.RawMessage
			if json.Unmarshal(fields["ids"], &ids) != nil {
				s.readable = false
				continue
			}
			for _, id := range ids {
				if string(id) == "null" {
					valid = false
				}
			}
			if !valid {
				s.readable = false
				continue
			}
		}
		switch kind {
		case "message":
			messageFields := map[string]json.RawMessage{}
			for _, key := range []string{"id", "class", "arrivedAtMs", "sender", "text", "meta"} {
				if value, ok := fields[key]; ok {
					messageFields[key] = value
				}
			}
			cleaned, err := json.Marshal(messageFields)
			if err != nil {
				s.readable = false
				continue
			}
			var message core.InboxMessage
			decoder := json.NewDecoder(bytes.NewReader(cleaned))
			decoder.UseNumber()
			if decoder.Decode(&message) != nil {
				s.readable = false
				continue
			}
			s.state.Messages = append(s.state.Messages, message)
			id := message.ID
			if index := strings.LastIndexByte(id, '-'); index >= 0 {
				id = id[index+1:]
			}
			if n, err := strconv.ParseUint(id, 10, 64); err == nil && n > s.state.NextID {
				s.state.NextID = n
			}
		case "drained":
			s.state.Messages = nil
		case "withdrawn":
			var id string
			if json.Unmarshal(fields["id"], &id) == nil {
				s.removeIDs(map[string]bool{id: true})
			} else {
				s.readable = false
			}
		case "read":
			var values []string
			if json.Unmarshal(fields["ids"], &values) != nil {
				s.readable = false
				continue
			}
			ids := make(map[string]bool, len(values))
			for _, id := range values {
				ids[id] = true
			}
			s.removeIDs(ids)
		case "counter":
			var nextID uint64
			if json.Unmarshal(fields["nextId"], &nextID) != nil {
				s.readable = false
			} else if nextID > s.state.NextID {
				s.state.NextID = nextID
			}
		}
	}
}

func (s *legacyInbox) removeIDs(ids map[string]bool) {
	keep := s.state.Messages[:0]
	for _, m := range s.state.Messages {
		if !ids[m.ID] {
			keep = append(keep, m)
		}
	}
	s.state.Messages = keep
}
