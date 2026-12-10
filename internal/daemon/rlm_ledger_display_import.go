package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/csmoke66/beehive/internal/db"
)

func init() { db.RegisterImporter(db.Importer{Area: "ledger_display", Run: importSubagentDisplays}) }

func importSubagentDisplays(ctx context.Context, home string, d *db.DB) error {
	var paths []string
	for _, root := range []string{filepath.Join(home, "session-artifacts"), filepath.Join(home, "sessions")} {
		err := filepath.WalkDir(root, func(path string, ent fs.DirEntry, err error) error {
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if !ent.IsDir() && ent.Name() == "rlm-subagent.json" {
				paths = append(paths, path)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	type row struct{ dir, status, payload string }
	var rows []row
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var entry RLMSubagentDisplayEntry
		if json.Unmarshal(data, &entry) != nil || entry.Type != "rlm_subagent" || !validSubagentStatus(entry.Status) {
			continue
		}
		dir := entry.SessionDir
		if dir == "" {
			dir = filepath.Dir(path)
		}
		rows = append(rows, row{CanonicalSessionPath(dir), entry.Status, string(data)})
	}
	if err := d.Tx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO rlm_subagent_display(session_dir,status,payload) VALUES(?,?,?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, row := range rows {
			if _, err := stmt.ExecContext(ctx, row.dir, row.status, row.payload); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	for _, path := range paths {
		rel, err := filepath.Rel(home, path)
		if err != nil {
			return err
		}
		dst := filepath.Join(db.LegacyDir(home, "ledger_display"), rel)
		if err = os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return err
		}
		if err = os.Rename(path, dst); err != nil {
			return err
		}
	}
	return nil
}
