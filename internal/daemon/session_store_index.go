package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"

	"github.com/google/uuid"
)

// AppendEntry adds an in-memory row to the active parent chain.
func (s *SessionFile) AppendEntry(kind string, fields map[string]json.RawMessage, timestamp string) string {
	id := s.nextEntryID()
	var parent *string
	if s.LeafID != "" {
		p := s.LeafID
		parent = &p
	}
	e := SessionStoreEntry{Type: kind, ID: id, ParentID: parent, Timestamp: timestamp, Fields: fields}
	s.byID[id] = len(s.Entries)
	s.Entries = append(s.Entries, e)
	s.LeafID = id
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
	index := newSessionStoreEntryIndex(s.Entries)
	index.setLeaf(s.LeafID)
	return index.branch()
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

// sessionEntryIndex keeps append-only parent links and the active leaf in a
// compact form. Parent and jump positions are fixed when an entry is added.
type sessionEntryIndex struct {
	entries []SessionStoreEntry
	byID    map[string]int
	chain   []sessionChainLink
	leafID  string
}

type sessionChainLink struct {
	parent int
	depth  int
	jump   int
}

func newSessionStoreEntryIndex(entries []SessionStoreEntry) *sessionEntryIndex {
	index := &sessionEntryIndex{byID: make(map[string]int, len(entries))}
	for _, entry := range entries {
		index.append(entry)
	}
	return index
}

func (index *sessionEntryIndex) append(entry SessionStoreEntry) {
	position := len(index.entries)
	link := sessionChainLink{parent: position, jump: position}
	if entry.ParentID != nil {
		if parent, ok := index.byID[*entry.ParentID]; ok {
			up := index.chain[parent]
			jump := index.chain[up.jump]
			if up.depth-jump.depth == jump.depth-index.chain[jump.jump].depth {
				link.jump = jump.jump
			} else {
				link.jump = parent
			}
			link.parent = parent
			link.depth = up.depth + 1
		}
	}
	index.entries = append(index.entries, entry)
	index.chain = append(index.chain, link)
	index.byID[entry.ID] = position
	index.leafID = entry.ID
}

func (index *sessionEntryIndex) ancestorAt(position, depth int) int {
	for index.chain[position].depth > depth {
		link := index.chain[position]
		if index.chain[link.jump].depth >= depth {
			position = link.jump
		} else {
			position = link.parent
		}
	}
	return position
}

func (index *sessionEntryIndex) branch() []SessionStoreEntry {
	if index.leafID == "" {
		return nil
	}
	position, ok := index.byID[index.leafID]
	if !ok {
		return nil
	}
	depth := index.chain[position].depth
	branch := make([]SessionStoreEntry, depth+1)
	for depth >= 0 {
		branch[depth] = index.entries[position]
		if depth == 0 {
			break
		}
		position = index.ancestorAt(position, depth-1)
		depth--
	}
	return branch
}

func (index *sessionEntryIndex) setLeaf(id string) {
	if id == "" {
		index.leafID = ""
		return
	}
	if _, ok := index.byID[id]; ok {
		index.leafID = id
	}
}
