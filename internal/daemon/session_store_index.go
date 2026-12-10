package daemon

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"

	"github.com/google/uuid"
)

// AppendEntry adds an in-memory row to the active parent chain.
func (s *SessionFile) AppendEntry(kind string, fields map[string]json.RawMessage, timestamp string) string {
	id := s.nextEntryID()
	parent := s.ActiveLeafID()
	e := SessionStoreEntry{Type: kind, ID: id, ParentID: parent, Timestamp: timestamp, Fields: fields}
	if s.Path != "" && !s.hasPending {
		s.pendingStart, s.hasPending = len(s.Entries), true
	}
	s.appendIndexedEntry(e)
	s.LeafID = id
	if s.Path == "" {
		s.publishStoreAppend(e)
	}
	return id
}

// AppendMessage appends a message envelope to the in-memory store.
func (s *SessionFile) AppendMessage(message json.RawMessage, timestamp string) string {
	return s.AppendEntry("message", map[string]json.RawMessage{"message": message}, timestamp)
}

func (s *SessionFile) nextEntryID() string {
	// A retained window cannot check short IDs against the unloaded history.
	if _, windowed := s.windowView(); windowed {
		return uuid.NewString()
	}
	return newSessionStoreEntryID(s.byID)
}

// newSessionStoreEntryID produces an unused short entry identifier.
func newSessionStoreEntryID(used map[string]int) string {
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

// Branch returns the active ancestry in oldest-first order.
func (s *SessionFile) Branch() []SessionStoreEntry {
	if s.ActiveLeafID() == nil {
		return nil
	}
	byID, chain := s.byID, s.chain
	if byID == nil || len(chain) != len(s.Entries) {
		byID, chain = indexSessionEntries(s.Entries)
	}
	position, ok := byID[s.LeafID]
	if !ok {
		return nil
	}
	branch := make([]SessionStoreEntry, chain[position].depth+1)
	for i := len(branch) - 1; i >= 0; i-- {
		branch[i] = s.Entries[position]
		position = chain[position].parent
	}
	return branch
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
func (s *SessionFile) Entry(id string) (SessionStoreEntry, bool) {
	i, ok := s.byID[id]
	if !ok {
		return SessionStoreEntry{}, false
	}
	return s.Entries[i], true
}

// foldChildUsageAttributions applies the newest attribution aggregate to its assistant row.
func foldChildUsageAttributions(entries []SessionStoreEntry) {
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

// sessionChainLink records an earlier parent and the row's depth.
type sessionChainLink struct {
	parent int
	depth  int
	jump   int
}

func appendChainLink(chain []sessionChainLink, byID map[string]int, entry SessionStoreEntry) []sessionChainLink {
	link := sessionChainLink{parent: len(chain), jump: len(chain)}
	if entry.ParentID != nil {
		if parent, ok := byID[*entry.ParentID]; ok {
			link.parent = parent
			up := chain[parent]
			link.depth = up.depth + 1
			link.jump = parent
			jump := chain[up.jump]
			if up.depth-jump.depth == jump.depth-chain[jump.jump].depth {
				link.jump = jump.jump
			}
		}
	}
	return append(chain, link)
}

func indexSessionEntries(entries []SessionStoreEntry) (map[string]int, []sessionChainLink) {
	byID := make(map[string]int, len(entries))
	chain := make([]sessionChainLink, 0, len(entries))
	for position, entry := range entries {
		chain = appendChainLink(chain, byID, entry)
		byID[entry.ID] = position
	}
	return byID, chain
}

func (s *SessionFile) indexedAnchor(id string) (int, bool) {
	leaf, hasLeaf := s.byID[s.LeafID]
	anchor, hasAnchor := s.byID[id]
	if s.ActiveLeafID() == nil || !hasLeaf || !hasAnchor || s.chain[anchor].depth > s.chain[leaf].depth {
		return 0, false
	}
	return anchor, s.ancestorAt(leaf, s.chain[anchor].depth) == anchor
}

func (s *SessionFile) ancestorAt(position, depth int) int {
	for s.chain[position].depth > depth {
		link := s.chain[position]
		position = link.parent
		if s.chain[link.jump].depth >= depth {
			position = link.jump
		}
	}
	return position
}

// appendIndexedEntry links a row without changing the selected leaf.
func (s *SessionFile) appendIndexedEntry(entry SessionStoreEntry) {
	fields := make(map[string]json.RawMessage, len(entry.Fields))
	for key, value := range entry.Fields {
		fields[key] = append(json.RawMessage(nil), value...)
	}
	entry.Fields = fields
	entry.ParentID = cloneString(entry.ParentID)
	entry.fieldOrder = append([]string(nil), entry.fieldOrder...)
	if s.byID == nil || len(s.chain) != len(s.Entries) {
		s.byID, s.chain = indexSessionEntries(s.Entries)
	}
	if entry.Type == "child_usage_attributed" {
		var targetID string
		aggregate := bytes.TrimSpace(entry.Fields["aggregateUsage"])
		if json.Unmarshal(entry.Fields["targetId"], &targetID) == nil && json.Valid(aggregate) && len(aggregate) > 0 && aggregate[0] == '{' {
			if position, ok := s.byID[targetID]; ok {
				target := &s.Entries[position]
				var message map[string]json.RawMessage
				var envelope struct {
					Role string `json:"role"`
				}
				if target.Type == "message" && json.Unmarshal(target.Fields["message"], &envelope) == nil && envelope.Role == "assistant" && json.Unmarshal(target.Fields["message"], &message) == nil && message != nil {
					message["usage"] = aggregate
					if encoded, err := json.Marshal(message); err == nil {
						if !s.bulkLoading {
							s.Entries = append([]SessionStoreEntry(nil), s.Entries...)
							target = &s.Entries[position]
						}
						fields := make(map[string]json.RawMessage, len(target.Fields))
						for key, value := range target.Fields {
							fields[key] = value
						}
						fields["message"] = encoded
						target.Fields = fields
					}
				}
			}
		}
	}
	s.chain = appendChainLink(s.chain, s.byID, entry)
	s.byID[entry.ID] = len(s.Entries)
	s.Entries = append(s.Entries, entry)
}
