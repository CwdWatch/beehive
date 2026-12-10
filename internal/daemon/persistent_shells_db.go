package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/csmoke66/beehive/internal/db"
)

func init() {
	db.Register(db.Migration{Area: "persistent_shells", Version: 1, SQL: `
        CREATE TABLE persistent_shells (id TEXT PRIMARY KEY, pid INTEGER NOT NULL, start_id TEXT NOT NULL,
            command TEXT NOT NULL, started_at TEXT NOT NULL, session_id TEXT NOT NULL,
            exit_code INTEGER, ended_at INTEGER);
        CREATE INDEX persistent_shells_session ON persistent_shells(session_id, started_at);
    `})
	db.RegisterImporter(db.Importer{Area: "persistent_shells", Run: importPersistentShells})
}

func importPersistentShells(ctx context.Context, home string, d *db.DB) error {
	dir := filepath.Join(home, persistentShellHome)
	for _, name := range []string{"cost-baselines.json"} {
		source := filepath.Join(home, name)
		if _, err := os.Stat(source); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		dest := db.LegacyDir(home, "persistent_shells")
		if err := os.MkdirAll(dest, 0700); err != nil {
			return err
		}
		if err := os.Rename(source, filepath.Join(dest, name)); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var paths []string
	err = d.Tx(ctx, func(tx *sql.Tx) error {
		for _, entry := range entries {
			if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			var shell persistentShell
			if err := json.Unmarshal(raw, &shell); err != nil {
				return err
			}
			var rc, ended any
			rcPath := persistentShellFile(home, shell.ID, "rc")
			if b, e := os.ReadFile(rcPath); e == nil {
				code, e := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
				if e != nil {
					return e
				}
				st, e := os.Stat(rcPath)
				if e != nil {
					return e
				}
				rc, ended = code, st.ModTime().UnixMilli()
				paths = append(paths, rcPath)
			} else if !os.IsNotExist(e) {
				return e
			}
			_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO persistent_shells(id,pid,start_id,command,started_at,session_id,exit_code,ended_at) VALUES(?,?,?,?,?,?,?,?)`, shell.ID, shell.PID, shell.StartID, shell.Command, shell.StartedAt, shell.SessionID, rc, ended)
			if err != nil {
				return err
			}
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(paths))
	for _, path := range paths {
		seen[path] = true
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if !entry.IsDir() && filepath.Ext(entry.Name()) == ".rc" && !seen[path] {
			paths = append(paths, path)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	dest := db.LegacyDir(home, "persistent_shells")
	if err := os.MkdirAll(dest, 0700); err != nil {
		return err
	}
	for _, path := range paths {
		if err := os.Rename(path, filepath.Join(dest, filepath.Base(path))); err != nil {
			return err
		}
	}
	return nil
}
