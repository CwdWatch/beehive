package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/db"
)

func init() { db.RegisterImporter(db.Importer{Area: "harness", Run: importHarness}) }

func importHarness(ctx context.Context, home string, d *db.DB) error {
	var files []string
	for _, root := range []string{filepath.Join(home, "harness"), filepath.Join(home, "session-artifacts")} {
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			name := entry.Name()
			if filepath.Base(filepath.Dir(path)) == "harness" || strings.Contains(filepath.Dir(path), string(filepath.Separator)+"harness"+string(filepath.Separator)+"groups"+string(filepath.Separator)) {
				if name == "harness_state.json" || strings.HasPrefix(name, "harness_state.pre-workflow-") && strings.HasSuffix(name, ".json") || name == "harness_state.json.bak-groups" {
					files = append(files, path)
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	for _, path := range files {
		rel, err := filepath.Rel(home, path)
		if err != nil {
			return err
		}
		parts := strings.Split(rel, string(filepath.Separator))
		scope := "global"
		if parts[0] == "session-artifacts" {
			scope = "local:" + parts[len(parts)-3]
		} else if len(parts) > 2 && parts[1] == "groups" {
			scope = "group:" + parts[2]
		}
		if filepath.Base(path) == "harness_state.json" {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			var doc struct {
				Entries     map[string]map[string]json.RawMessage `json:"entries"`
				Refinements []json.RawMessage                     `json:"refinements"`
			}
			if err := json.Unmarshal(data, &doc); err != nil {
				return fmt.Errorf("read %s: %w", path, err)
			}
			if err := d.Tx(ctx, func(tx *sql.Tx) error {
				for kind, rows := range doc.Entries {
					for id, payload := range rows {
						var meta struct {
							UpdatedAt string `json:"updated_at"`
						}
						if err := json.Unmarshal(payload, &meta); err != nil {
							return err
						}
						if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO harness_entries(scope,kind,id,payload,updated_at) VALUES(?,?,?,?,?)`, scope, kind, id, string(payload), meta.UpdatedAt); err != nil {
							return err
						}
					}
				}
				for seq, payload := range doc.Refinements {
					var event struct {
						ID string `json:"id"`
					}
					if err := json.Unmarshal(payload, &event); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO harness_refinements(scope,seq,id,payload) VALUES(?,?,?,?)`, scope, seq, event.ID, string(payload)); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				return fmt.Errorf("import %s: %w", path, err)
			}
		}
		target := filepath.Join(db.LegacyDir(home, "harness"), rel)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		if err := os.Rename(path, target); err != nil {
			return err
		}
	}
	return nil
}
