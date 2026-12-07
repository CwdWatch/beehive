package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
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

type headerGate uint8

const (
	headerUnjudged headerGate = iota
	headerValid
	headerNotSession
)

func boundedRosterHeader(file *os.File) headerGate {
	line, ok := readFirstLineBoundedFrom(file, SessionListHeaderReadMaxBytes)
	if !ok {
		return headerUnjudged
	}
	if !utf8.Valid(line) {
		return headerNotSession
	}
	text := strings.TrimSpace(string(line))
	if text == "" {
		return headerUnjudged
	}
	var value any
	if json.Unmarshal([]byte(text), &value) != nil {
		return headerUnjudged
	}
	if _, ok := parseSessionHeaderLine(text); ok {
		return headerValid
	}
	return headerNotSession
}

func rosterSessionInfo(path string) (SessionInfo, bool) {
	file, err := os.Open(path)
	if err != nil {
		return SessionInfo{}, false
	}
	defer file.Close()
	if boundedRosterHeader(file) == headerNotSession {
		return SessionInfo{}, false
	}
	info, behind := readSessionInfoHandle(file, path)
	if behind {
		persistInfoSidecar(path)
	}
	return info, behind || info.Path != ""
}

func snapshotSessionFiles(dir string, cursor *string) (string, []string, int) {
	rosterSnapshots.Lock()
	defer rosterSnapshots.Unlock()
	now := time.Now()
	for id, snapshot := range rosterSnapshots.entries {
		if now.Sub(snapshot.last) >= 5*time.Minute {
			delete(rosterSnapshots.entries, id)
		}
	}
	if cursor != nil && strings.HasPrefix(*cursor, "snapshot:") {
		parts := strings.Split(strings.TrimPrefix(*cursor, "snapshot:"), ":")
		if len(parts) == 2 {
			offset, err := strconv.Atoi(parts[1])
			snapshot, found := rosterSnapshots.entries[parts[0]]
			if err == nil && !strings.HasPrefix(parts[1], "-") && found && snapshot.dir == dir && offset >= 0 && offset <= len(snapshot.files) {
				snapshot.last = now
				rosterSnapshots.entries[parts[0]] = snapshot
				return parts[0], snapshot.files, offset
			}
		}
	}
	entries, err := os.ReadDir(dir)
	type fileKey struct {
		path     string
		modified time.Time
	}
	keys := make([]fileKey, 0)
	if err == nil {
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			if entry.Name() != ".jsonl" && filepath.Ext(path) == ".jsonl" {
				if info, err := os.Stat(path); err == nil {
					modified := info.ModTime()
					if modified.Before(time.Unix(0, 0)) {
						modified = time.Unix(0, 0)
					}
					keys = append(keys, fileKey{path, modified})
				}
			}
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].modified.Equal(keys[j].modified) {
			left, right := filepath.Base(keys[i].path), filepath.Base(keys[j].path)
			leftLossy, rightLossy := string([]rune(left)), string([]rune(right))
			if leftLossy == rightLossy {
				return keys[i].path < keys[j].path
			}
			return leftLossy < rightLossy
		}
		return keys[i].modified.After(keys[j].modified)
	})
	files := make([]string, len(keys))
	for i, key := range keys {
		files[i] = key.path
	}
	return uuid.NewString(), files, 0
}

// listSessionsWith streams folded rows while preserving the initial mtime order.
func listSessionsWith(dir string, cursor *string, limit *int, onRow func(index, total int, info SessionInfo) bool) SessionPage {
	id, files, start := snapshotSessionFiles(dir, cursor)
	remainingFiles := files[start:]
	walk := len(remainingFiles)
	if limit != nil {
		walk = *limit
		if walk < 1 {
			walk = 1
		}
		if walk > len(remainingFiles) {
			walk = len(remainingFiles)
		}
	}
	infos := make([]SessionInfo, 0)
	walked := 0
	for index, path := range remainingFiles[:walk] {
		walked = index + 1
		info, ok := rosterSessionInfo(path)
		if !ok {
			continue
		}
		if !onRow(index, walk, info) {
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
		for key, snapshot := range rosterSnapshots.entries {
			if time.Since(snapshot.last) >= 5*time.Minute {
				delete(rosterSnapshots.entries, key)
			}
		}
		if _, exists := rosterSnapshots.entries[id]; !exists && len(rosterSnapshots.entries) >= 32 {
			oldest := ""
			var at time.Time
			for key, snapshot := range rosterSnapshots.entries {
				if oldest == "" || snapshot.last.Before(at) {
					oldest, at = key, snapshot.last
				}
			}
			delete(rosterSnapshots.entries, oldest)
		}
		rosterSnapshots.entries[id] = rosterSnapshot{dir: dir, files: files, last: time.Now()}
		rosterSnapshots.Unlock()
	}
	return SessionPage{Infos: infos, Remaining: remaining, NextCursor: next}
}

func listSessions(dir string) []SessionInfo {
	return listSessionsWith(dir, nil, nil, func(_, _ int, _ SessionInfo) bool { return true }).Infos
}
