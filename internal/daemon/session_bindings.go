package daemon

import (
	"github.com/csmoke66/beehive/internal/db"
	"path/filepath"
	"sort"
	"sync"
)

// sessionBinding is a durable identity and its latest resident active id.
type sessionBinding struct {
	ActiveSessionID string
	SessionID       *string
	SessionFile     *string
}

// sessionBindingTable remembers file-backed session bindings across worker replacement.
type sessionBindingTable struct {
	persistMu     sync.Mutex
	database      *db.DB
	socketPath    string
	mu            sync.Mutex
	byActiveID    map[string]*sessionBinding
	bySessionFile map[string]*sessionBinding
}

func newSessionBindingTable() *sessionBindingTable {
	return &sessionBindingTable{byActiveID: map[string]*sessionBinding{}, bySessionFile: map[string]*sessionBinding{}}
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
func (t *sessionBindingTable) record(active string, sessionID, sessionFile *string) ([]string, *sessionBinding, bool) {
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
	b := &sessionBinding{ActiveSessionID: active, SessionID: sid, SessionFile: &f}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.byActiveID == nil {
		t.byActiveID = map[string]*sessionBinding{}
		t.bySessionFile = map[string]*sessionBinding{}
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
func (t *sessionBindingTable) bindingFor(active string) *sessionBinding {
	if active == "" {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.byActiveID[active]
}
func (t *sessionBindingTable) forgetFile(file string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.bySessionFile, file)
	for id, b := range t.byActiveID {
		if b.SessionFile != nil && *b.SessionFile == file {
			delete(t.byActiveID, id)
		}
	}
}
