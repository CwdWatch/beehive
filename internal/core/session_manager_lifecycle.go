package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

func newSessionManager(cwd, sessionDir string, sessionFile *string, persist bool) *SessionManager {
	if persist {
		_ = os.MkdirAll(sessionDir, 0700)
	}
	manager := &SessionManager{sessionDir: sessionDir, cwd: cwd, persist: persist, appendOwnership: Unleased, byID: make(map[string]int), labelsByID: make(map[string]string), labelTimestampsByID: make(map[string]string)}
	if sessionFile != nil {
		manager.setSessionFile(*sessionFile, nil)
	} else {
		manager.NewSession(NewSessionOptions{})
	}
	return manager
}
func NewSessionManager(cwd string) *SessionManager { return InMemory(cwd) }

// OpenWindowedSessionManager opens the retained context without loading older transcript rows.
func OpenWindowedSessionManager(cwd, ref string) (*SessionManager, error) {
	store, err := DefaultTranscripts()
	if err != nil {
		return nil, err
	}
	id := SessionIDFromRef(ref)
	window, err := OpenWindow(store, id)
	if err != nil {
		return nil, err
	}
	manager := NewSessionManager(cwd)
	if window == nil {
		manager.SetSessionFile(id, nil)
		return manager, nil
	}
	entries := window.Entries()
	var header types.SessionHeader
	if len(entries) == 0 || entries[0].Type != "session" || json.Unmarshal(mustMarshalObject(entries[0].Fields), &header) != nil || header.Version == nil || *header.Version < CurrentSessionVersion || (header.ParentSession != nil && !ValidRLMDepth(header.RlmDepth)) {
		manager.SetSessionFile(id, nil)
		return manager, nil
	}
	manager.sessionID = id
	manager.sessionFile = &id
	manager.AdoptWindow(window)
	return manager, nil
}

func Persisted(cwd, sessionDir string) *SessionManager {
	return newSessionManager(cwd, sessionDir, nil, true)
}
func InMemory(cwd string) *SessionManager { return newSessionManager(cwd, cwd, nil, false) }
func InMemoryInSessionDir(cwd, sessionDir string) *SessionManager {
	return newSessionManager(cwd, sessionDir, nil, false)
}
func OpenSession(cwd, sessionDir, sessionFile string) *SessionManager {
	path := sessionFile
	return newSessionManager(cwd, sessionDir, &path, true)
}

func ForkFrom(SourcePath, targetCWD, sessionDir string) (*SessionManager, error) {
	entries, err := loadEntriesFromFile(SourcePath, false)
	if err != nil || len(entries) == 0 {
		return nil, fmt.Errorf("Cannot fork: source session file is empty or invalid: %s", SourcePath)
	}
	var header *types.SessionHeader
	for i := range entries {
		if entries[i].Type == "session" {
			var h types.SessionHeader
			if json.Unmarshal(mustMarshalObject(entries[i].Fields), &h) == nil {
				header = &h
				break
			}
		}
	}
	if header == nil {
		return nil, fmt.Errorf("Cannot fork: source session has no header: %s", SourcePath)
	}
	if MigrateToCurrentVersion(entries) {
	}
	depth := ResolveSessionRLMDepth(SessionHeaderMetadata{RLMDepth: header.RlmDepth})
	fork := Persisted(targetCWD, sessionDir)
	parent := SourcePath
	fork.NewSession(NewSessionOptions{ParentSession: &parent, RLMDepth: &depth})
	branch := forkedBranchEntries(entries)
	fork.refreshHasAssistantEntry(branch)
	fork.AdoptEntries(branch)
	if err := fork.FlushNow(); err != nil {
		return nil, err
	}
	return fork, nil
}
func loadEntriesFromFile(path string, _ bool) ([]types.FileEntry, error) {
	store, err := DefaultTranscripts()
	if err != nil {
		return nil, err
	}
	id := SessionIDFromRef(path)
	header, err := store.Header(context.Background(), id)
	if err != nil {
		return nil, err
	}
	lines, _, err := store.Lines(context.Background(), id, 0)
	if err != nil {
		return nil, err
	}
	return parseSessionEntries(header + "\n" + strings.Join(lines, "\n")), nil
}
func forkedBranchEntries(entries []types.FileEntry) []types.FileEntry {
	droppedParent := make(map[string]*string)
	for _, entry := range entries {
		if entry.Type == "git_state" && entry.ID != "" {
			droppedParent[entry.ID] = entry.ParentID
		}
	}
	resolved := make(map[string]*string)
	out := make([]types.FileEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Type == "session" || entry.Type == "git_state" {
			continue
		}
		parent := entry.ParentID
		if parent != nil {
			if _, dropped := droppedParent[*parent]; dropped {
				parent = resolveDroppedAncestor(droppedParent, resolved, *parent)
			}
		}
		if sameOptionalString(entry.ParentID, parent) {
			out = append(out, entry)
			continue
		}
		entry.Fields.Set("parentId", mustMarshalObject(parent))
		if parent == nil {
			entry.Fields.Set("parentId", json.RawMessage("null"))
		}
		entry.ParentID = parent
		out = append(out, entry)
	}
	return out
}
func resolveDroppedAncestor(dropped map[string]*string, resolved map[string]*string, start string) *string {
	path := make([]string, 0)
	seen := make(map[string]bool)
	current := new(start)
	for current != nil {
		id := *current
		if answer, ok := resolved[id]; ok {
			for _, node := range path {
				resolved[node] = answer
			}
			return answer
		}
		if seen[id] {
			return new(id)
		}
		seen[id] = true
		next, ok := dropped[id]
		if !ok {
			answer := new(id)
			for _, node := range path {
				resolved[node] = answer
			}
			return answer
		}
		path = append(path, id)
		current = next
	}
	for _, node := range path {
		resolved[node] = nil
	}
	return nil
}
func sameOptionalString(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
func (m *SessionManager) AdoptWindow(window *WindowedSessionStore) {
	m.admittedUserRows = nil
	entries, _ := window.TakeRetained()
	m.fileEntries = entries
	m.buildIndex()
	leaf := window.LeafID()
	m.leafID = &leaf
	m.hasAssistantEntry = true
	m.flushed = true
	m.window = window
}
func (m *SessionManager) SetAppendOwnership(ownership AppendOwnership) { m.appendOwnership = ownership }
func (m *SessionManager) SetSessionFile(path string, preloaded []types.FileEntry) {
	m.setSessionFile(path, preloaded)
}
func (m *SessionManager) setSessionFile(path string, preloaded []types.FileEntry) {
	m.window = nil
	candidate := SessionIDFromRef(path)
	m.sessionFile = &candidate
	entries := preloaded
	if entries == nil {
		entries, _ = loadEntriesFromFile(candidate, false)
	}
	if len(entries) == 0 {
		m.NewSession(NewSessionOptions{ID: &candidate})
		return
	}
	m.refreshHasAssistantEntry(entries)
	m.sessionID = candidate
	shouldRewrite := MigrateToCurrentVersion(entries)
	if entries[0].Type == "session" {
		var header types.SessionHeader
		if json.Unmarshal(mustMarshalObject(entries[0].Fields), &header) == nil && header.ParentSession != nil && !ValidRLMDepth(header.RlmDepth) {
			depth := ResolveSessionRLMDepth(SessionHeaderMetadata{RLMDepth: header.RlmDepth})
			entries[0].Fields.Set("rlmDepth", mustMarshalObject(depth))
			shouldRewrite = true
		}
	}
	m.fileEntries = entries
	if shouldRewrite {
		m.rewriteFile()
	}
	m.buildIndex()
	m.flushed = true
}
func (m *SessionManager) NewSession(options NewSessionOptions) *string {
	sessionID := CreateSessionID()
	if options.ID != nil {
		sessionID = *options.ID
	}
	var path *string
	if m.persist {
		path = &sessionID
	}
	timestamp := FormatISONow()
	var git *GitContext
	if m.persist {
		git = CaptureGitContext(m.cwd)
	}
	var depth *uint64
	if options.RLMDepth != nil {
		v := *options.RLMDepth
		depth = &v
	} else if options.ParentSession != nil {
		v := uint64(0)
		depth = &v
	} else if v, err := RootRLMDepthFromEnv(); err == nil {
		depth = &v
	} else {
		v := uint64(0)
		depth = &v
	}
	header := types.SessionHeader{Version: new(CurrentSessionVersion), ID: sessionID, Timestamp: timestamp, Cwd: m.cwd, ParentSession: options.ParentSession, RlmDepth: depth, Git: toTypesGit(git)}
	entry, err := makeSessionFileEntry("session", entryBase{}, header)
	if err != nil {
		panic(err)
	}
	m.sessionID = sessionID
	m.fileEntries = []types.FileEntry{entry}
	m.admittedUserRows = nil
	m.window = nil
	m.hasAssistantEntry = false
	m.byID = make(map[string]int)
	m.labelsByID = make(map[string]string)
	m.labelTimestampsByID = make(map[string]string)
	m.leafID = nil
	m.flushed = false
	if m.persist {
		m.sessionFile = path
	}
	if path == nil {
		return nil
	}
	result := *path
	return &result
}
func toTypesGit(git *GitContext) *types.GitContext {
	if git == nil {
		return nil
	}
	return &types.GitContext{RepoURL: git.RepoURL, Commit: git.Commit, Branch: git.Branch}
}
func (m *SessionManager) MaterializeSessionFile(sessionDir *string) string {
	if m.window != nil {
		panic("hydrate full session history before this operation")
	}
	if m.sessionFile != nil {
		return *m.sessionFile
	}
	dir := m.cwd + string(os.PathSeparator) + "sessions"
	if m.sessionDir != "" {
		dir = m.sessionDir
	}
	if sessionDir != nil {
		dir = *sessionDir
	}
	_ = os.MkdirAll(dir, 0700)
	previous := m.getHeader()
	id := CreateSessionID()
	path := id
	m.sessionDir = dir
	m.sessionID = id
	m.sessionFile = &path
	m.persist = true
	timestamp := FormatISONow()
	git := CaptureGitContext(m.cwd)
	var parent *string
	var depth uint64
	if previous != nil {
		parent = previous.ParentSession
		if previous.RlmDepth != nil {
			depth = *previous.RlmDepth
		}
	}
	headerPayload := types.SessionHeader{Version: new(CurrentSessionVersion), ID: id, Timestamp: timestamp, Cwd: m.cwd, ParentSession: parent, RlmDepth: &depth, Git: toTypesGit(git)}
	header, err := makeSessionFileEntry("session", entryBase{}, headerPayload)
	if err != nil {
		panic(err)
	}
	rest := m.fileEntries
	hasAssistant := false
	for _, entry := range rest {
		if entry.Type == "message" && entryRole(entry) == "assistant" {
			hasAssistant = true
			break
		}
	}
	m.fileEntries = append([]types.FileEntry{header}, rest...)
	m.hasAssistantEntry = hasAssistant
	m.rewriteFile()
	m.flushed = true
	return path
}
func (m *SessionManager) AdoptEntries(entries []types.FileEntry) {
	m.admittedUserRows = nil
	m.window = nil
	header := -1
	for i, entry := range m.fileEntries {
		if entry.Type == "session" {
			header = i
			break
		}
	}
	if header >= 0 {
		prefix := append([]types.FileEntry(nil), m.fileEntries[:header+1]...)
		m.fileEntries = append(prefix, entries...)
	} else {
		m.fileEntries = entries
	}
	m.buildIndex()
}
func (m *SessionManager) FlushNow() error    { return m.flushNow() }
func (m *SessionManager) SessionID() string  { return m.sessionID }
func (m *SessionManager) SessionDir() string { return m.sessionDir }
func (m *SessionManager) CWD() string        { return m.cwd }
func (m *SessionManager) Persist() bool      { return m.persist }
func (m *SessionManager) ErrorIfWindowed() error {
	if m.window != nil {
		return errors.New("hydrate full session history before this operation")
	}
	return nil
}
func pathDisplay(path string) string      { return filepath.Clean(path) }
func isEmptySessionPath(path string) bool { return strings.TrimSpace(path) == "" }
