package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SessionPage is one stable slice of a saved-session directory scan.
type SessionPage struct {
	Infos      []SessionInfo
	Remaining  int
	NextCursor *string
}

type rosterSnapshot struct {
	dir   string
	files []string
	last  time.Time
}

var rosterSnapshots = struct {
	sync.Mutex
	entries map[string]rosterSnapshot
}{entries: make(map[string]rosterSnapshot)}

func snapshotSessionFiles(dir string, cursor *string) (string, []string, int) {
	rosterSnapshots.Lock()
	defer rosterSnapshots.Unlock()
	now := time.Now()
	for id, s := range rosterSnapshots.entries {
		if now.Sub(s.last) >= 5*time.Minute {
			delete(rosterSnapshots.entries, id)
		}
	}
	if cursor != nil && strings.HasPrefix(*cursor, "snapshot:") {
		parts := strings.Split(strings.TrimPrefix(*cursor, "snapshot:"), ":")
		if len(parts) == 2 {
			off, e := strconv.Atoi(parts[1])
			s, ok := rosterSnapshots.entries[parts[0]]
			if e == nil && ok && s.dir == dir && off >= 0 && off <= len(s.files) {
				s.last = now
				rosterSnapshots.entries[parts[0]] = s
				return parts[0], s.files, off
			}
		}
	}
	entries, err := os.ReadDir(dir)
	files := make([]string, 0)
	if err == nil {
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			if filepath.Ext(p) == ".jsonl" {
				if _, err := e.Info(); err == nil {
					files = append(files, p)
				}
			}
		}
	}
	sort.Slice(files, func(i, j int) bool {
		a, _ := os.Stat(files[i])
		b, _ := os.Stat(files[j])
		if a == nil || b == nil {
			return files[i] < files[j]
		}
		if a.ModTime().Equal(b.ModTime()) {
			return filepath.Base(files[i]) < filepath.Base(files[j])
		}
		return a.ModTime().After(b.ModTime())
	})
	id := fmt.Sprintf("%x", now.UnixNano())
	return id, files, 0
}

// listSessionsWith streams folded rows while preserving the initial mtime order.
func listSessionsWith(dir string, cursor *string, limit *int, onRow func(index, total int, info SessionInfo) bool) SessionPage {
	id, files, start := snapshotSessionFiles(dir, cursor)
	remainingFiles := files[start:]
	walk := len(remainingFiles)
	if limit != nil && *limit > 0 && *limit < walk {
		walk = *limit
	}
	infos := make([]SessionInfo, 0)
	walked := 0
	for i, p := range remainingFiles[:walk] {
		walked = i + 1
		info, err := readSessionInfo(p)
		if err != nil {
			continue
		}
		if !onRow(i, walk, info) {
			break
		}
		infos = append(infos, info)
	}
	remaining := len(remainingFiles) - walked
	var next *string
	if remaining > 0 {
		token := fmt.Sprintf("snapshot:%s:%d", id, start+walked)
		next = &token
		rosterSnapshots.Lock()
		if len(rosterSnapshots.entries) >= 32 {
			var oldest string
			var at time.Time
			for k, v := range rosterSnapshots.entries {
				if oldest == "" || v.last.Before(at) {
					oldest, at = k, v.last
				}
			}
			delete(rosterSnapshots.entries, oldest)
		}
		rosterSnapshots.entries[id] = rosterSnapshot{dir, files, time.Now()}
		rosterSnapshots.Unlock()
	}
	return SessionPage{infos, remaining, next}
}

func listSessions(dir string) []SessionInfo {
	return listSessionsWith(dir, nil, nil, func(_, _ int, _ SessionInfo) bool { return true }).Infos
}
