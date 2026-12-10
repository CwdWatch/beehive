package core

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/csmoke66/beehive/internal/db"
)

func init() {
	db.Register(db.Migration{Area: "session-sweep", Version: 1, SQL: `
 CREATE TABLE workflow_run_policies (session_id TEXT PRIMARY KEY, policy TEXT NOT NULL);
 CREATE TABLE session_subagent_policies (session_id TEXT PRIMARY KEY, policy TEXT NOT NULL);
 CREATE TABLE session_prompt_segments (session_id TEXT PRIMARY KEY, edits TEXT NOT NULL);
 `})
	db.RegisterImporter(db.Importer{Area: "session-sweep", Run: importSessionSweep})
}

func importSessionSweep(ctx context.Context, home string, d *db.DB) error {
	root := filepath.Join(home, "session-artifacts")
	type item struct{ path, id, table, col, data string }
	var items []item
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		var table, col string
		switch entry.Name() {
		case "workflow-policy.json":
			table, col = "workflow_run_policies", "policy"
		case "subagent-policy.json":
			table, col = "session_subagent_policies", "policy"
		case "prompt-segments.json":
			table, col = "session_prompt_segments", "edits"
		default:
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		items = append(items, item{path, SessionIDFromRef(filepath.Base(filepath.Dir(path))), table, col, string(data)})
		return nil
	})
	if err != nil {
		return err
	}
	if err := d.Tx(ctx, func(tx *sql.Tx) error {
		for _, it := range items {
			if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO "+it.table+"(session_id, "+it.col+") VALUES (?, ?)", it.id, it.data); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	for _, it := range items {
		rel, err := filepath.Rel(root, it.path)
		if err != nil {
			return err
		}
		dst := filepath.Join(db.LegacyDir(home, "session-sweep"), rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return err
		}
		if err := os.Rename(it.path, dst); err != nil {
			return err
		}
	}
	return nil
}
