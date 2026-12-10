package daemon

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/csmoke66/beehive/internal/db"
)

// importOldRegistries imports older per-parent registries before moving them aside.
func importOldRegistries(ctx context.Context, home string, d *db.DB) error {
	root := filepath.Join(home, "session-artifacts")
	var paths []string
	err := filepath.WalkDir(root, func(path string, ent fs.DirEntry, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !ent.IsDir() && ent.Name() == "rlm-subagents.jsonl" {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return nil
	}
	parents := map[string]string{}
	sessions := filepath.Join(home, "sessions")
	entries, err := os.ReadDir(sessions)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, ent := range entries {
		if ent.IsDir() || filepath.Ext(ent.Name()) != ".jsonl" {
			continue
		}
		path := filepath.Join(sessions, ent.Name())
		f, e := os.Open(path)
		if e != nil {
			return e
		}
		var header struct {
			ID string `json:"id"`
		}
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 4096), LegacyRegistryHeaderReadMaxBytes)
		if scanner.Scan() {
			_ = json.Unmarshal(scanner.Bytes(), &header)
		}
		_ = f.Close()
		if header.ID != "" {
			parents[header.ID] = CanonicalSessionPath(path)
		}
	}
	type row struct {
		parent  string
		entry   LegacyRLMSubagentEntry
		payload string
	}
	var rows []row
	sources := make(map[string]string)
	for _, path := range paths {
		data, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		sources[path] = string(data)
		parent := parents[filepath.Base(filepath.Dir(path))]
		latest := map[string]LegacyRLMSubagentEntry{}
		for _, line := range strings.Split(string(data), "\n") {
			var entry LegacyRLMSubagentEntry
			if json.Unmarshal([]byte(line), &entry) != nil || entry.ChildID == "" || entry.SessionFile == "" || !validSubagentStatus(entry.Status) {
				continue
			}
			latest[entry.ChildID] = entry
		}
		for _, entry := range latest {
			p := parent
			if entry.ParentSessionFile != "" {
				p = CanonicalSessionPath(entry.ParentSessionFile)
			}
			if p == "" {
				continue
			}
			payload, e := json.Marshal(entry)
			if e != nil {
				return e
			}
			rows = append(rows, row{p, entry, string(payload)})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].parent != rows[j].parent {
			return rows[i].parent < rows[j].parent
		}
		return rows[i].entry.ChildID < rows[j].entry.ChildID
	})
	byParent := make(map[string][]row)
	for _, r := range rows {
		byParent[r.parent] = append(byParent[r.parent], r)
	}
	type queued struct {
		path  string
		depth uint32
	}
	var queue []queued
	visited := make(map[string]bool)
	for _, ent := range entries {
		if ent.IsDir() || filepath.Ext(ent.Name()) != ".jsonl" {
			continue
		}
		path := CanonicalSessionPath(filepath.Join(sessions, ent.Name()))
		visited[path] = true
		queue = append(queue, queued{path: path})
	}
	var seeds []row
	for len(queue) > 0 {
		parent := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		for _, r := range byParent[parent.path] {
			child := CanonicalSessionPath(r.entry.SessionFile)
			if r.entry.Status == "deleted" || r.entry.SessionName == "" || visited[child] {
				continue
			}
			visited[child] = true
			if r.entry.RLMDepth == 0 {
				r.entry.RLMDepth = parent.depth + 1
			}
			seeds = append(seeds, r)
			queue = append(queue, queued{path: child, depth: r.entry.RLMDepth})
		}
	}
	err = d.Tx(ctx, func(tx *sql.Tx) error {
		for path, payload := range sources {
			if _, e := tx.ExecContext(ctx, `INSERT OR IGNORE INTO rlm_legacy_registry_sources(source,payload) VALUES(?,?)`, path, payload); e != nil {
				return e
			}
		}
		key := filepath.Base(rlmLedgerPath(home, sessions))
		var count int
		if e := tx.QueryRowContext(ctx, `SELECT count(*) FROM rlm_ledger_events WHERE ledger_key=?`, key).Scan(&count); e != nil {
			return e
		}
		for _, r := range rows {
			if _, e := tx.ExecContext(ctx, `INSERT OR IGNORE INTO rlm_legacy_registry(parent,child_id,payload) VALUES(?,?,?)`, r.parent, r.entry.ChildID, r.payload); e != nil {
				return e
			}
		}
		if count != 0 {
			return nil
		}
		for _, r := range seeds {
			record, e := json.Marshal(map[string]any{"v": 1, "op": "spawn", "at": NowISO(), "childId": r.entry.ChildID, "parent": r.parent, "child": CanonicalSessionPath(r.entry.SessionFile), "depth": r.entry.RLMDepth, "name": r.entry.SessionName})
			if e != nil {
				return e
			}
			if _, e = tx.ExecContext(ctx, `INSERT INTO rlm_ledger_events(ledger_key,payload) VALUES(?,?)`, key, string(record)); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, path := range paths {
		rel, e := filepath.Rel(home, path)
		if e != nil {
			return e
		}
		dst := filepath.Join(db.LegacyDir(home, "ledger_old_registry"), rel)
		if e = os.MkdirAll(filepath.Dir(dst), 0700); e != nil {
			return e
		}
		if e = os.Rename(path, dst); e != nil {
			return e
		}
	}
	return nil
}
