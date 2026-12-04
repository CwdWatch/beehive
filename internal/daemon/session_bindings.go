package daemon

import (
	"path/filepath"
	"sort"
	"sync"
)

// SessionBinding is a durable identity and its latest resident active id.
type SessionBinding struct {
	ActiveSessionID string
	SessionID       *string
	SessionFile     *string
}

// SessionBindingTable remembers file-backed session bindings across worker replacement.
type SessionBindingTable struct {
	mu            sync.Mutex
	byActiveID    map[string]*SessionBinding
	bySessionFile map[string]*SessionBinding
}

func NewSessionBindingTable() *SessionBindingTable {
	return &SessionBindingTable{byActiveID: map[string]*SessionBinding{}, bySessionFile: map[string]*SessionBinding{}}
}
func canonicalBindingPath(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		if a, e := filepath.Abs(p); e == nil {
			return a
		}
		return p
	}
	return path
}
func (t *SessionBindingTable) Record(active string, sessionID, sessionFile *string) ([]string, *SessionBinding, bool) {
	if active == "" || sessionFile == nil || *sessionFile == "" {
		return nil, nil, false
	}
	file := canonicalBindingPath(*sessionFile)
	var sid *string
	if sessionID != nil && *sessionID != "" {
		v := *sessionID
		sid = &v
	}
	f := file
	b := &SessionBinding{ActiveSessionID: active, SessionID: sid, SessionFile: &f}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.byActiveID == nil {
		t.byActiveID = map[string]*SessionBinding{}
		t.bySessionFile = map[string]*SessionBinding{}
	}
	t.byActiveID[active] = b
	ids := []string{}
	for id, old := range t.byActiveID {
		if old.SessionFile != nil && *old.SessionFile == file && sid != nil && old.SessionID != nil && *old.SessionID == *sid && old.ActiveSessionID != active {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	t.bySessionFile[file] = b
	for _, id := range ids {
		t.byActiveID[id] = b
	}
	return ids, b, len(ids) > 0
}
func (t *SessionBindingTable) BindingFor(active string) *SessionBinding {
	if active == "" {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.byActiveID[active]
}
func (t *SessionBindingTable) ForgetFile(file string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.bySessionFile, file)
	for id, b := range t.byActiveID {
		if b.SessionFile != nil && *b.SessionFile == file {
			delete(t.byActiveID, id)
		}
	}
}
