package core

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/db"
)

func init() {
	db.Register(db.Migration{Area: "refinement", Version: 1, SQL: `CREATE TABLE refinement_history (seq INTEGER PRIMARY KEY, store TEXT NOT NULL, payload TEXT NOT NULL, source TEXT, line INTEGER, UNIQUE(source, line)); CREATE INDEX refinement_history_store ON refinement_history(store, seq);`})
	db.RegisterImporter(db.Importer{Area: "refinement", Run: importRefinementHistory})
}

func refinementHome(dir string) string {
	dir = filepath.Clean(dir)
	for p := dir; ; p = filepath.Dir(p) {
		if filepath.Base(p) == HARNESS_STATE_DIR_NAME {
			return filepath.Dir(p)
		}
		if filepath.Dir(p) == p {
			return filepath.Dir(dir)
		}
	}
}

func LoadGlobalRefinementHistory(dir string) []RefinementResult {
	d, err := db.OpenHome(refinementHome(dir))
	if err != nil {
		return nil
	}
	rows, err := d.Query(`SELECT payload FROM refinement_history WHERE store = ? ORDER BY seq`, filepath.Clean(dir))
	if err != nil {
		return nil
	}
	defer rows.Close()
	var results []RefinementResult
	for rows.Next() {
		var payload string
		var r RefinementResult
		if rows.Scan(&payload) != nil || json.Unmarshal([]byte(payload), &r) != nil {
			continue
		}
		if r.Scope == nil {
			scope := HarnessScopeGlobal
			r.Scope = &scope
		}
		results = append(results, r)
	}
	return results
}

func AppendGlobalRefinement(dir string, result RefinementResult) error {
	payload, err := json.Marshal(result)
	if err != nil {
		return err
	}
	d, err := db.OpenHome(refinementHome(dir))
	if err != nil {
		return err
	}
	_, err = d.Exec(`INSERT INTO refinement_history(store,payload) VALUES (?,?)`, filepath.Clean(dir), string(payload))
	return err
}

func importRefinementHistory(ctx context.Context, home string, d *db.DB) error {
	root := filepath.Join(home, HARNESS_STATE_DIR_NAME)
	var paths []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !entry.IsDir() && entry.Name() == REFINEMENT_HISTORY_FILE_NAME {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		err = d.Tx(ctx, func(tx *sql.Tx) error {
			stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO refinement_history(store,payload,source,line) VALUES (?,?,?,?)`)
			if err != nil {
				return err
			}
			defer stmt.Close()
			scanner := bufio.NewScanner(f)
			scanner.Buffer(make([]byte, 4096), 16*1024*1024)
			n := 0
			for scanner.Scan() {
				n++
				text := strings.TrimSpace(scanner.Text())
				var r RefinementResult
				if text == "" || json.Unmarshal([]byte(text), &r) != nil {
					continue
				}
				if _, err := stmt.ExecContext(ctx, filepath.Clean(filepath.Dir(path)), text, path, n); err != nil {
					return err
				}
			}
			return scanner.Err()
		})
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		rel, err := filepath.Rel(home, path)
		if err != nil {
			return err
		}
		dest := filepath.Join(db.LegacyDir(home, "refinement"), rel)
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return err
		}
		if err := os.Rename(path, dest); err != nil {
			return fmt.Errorf("archive refinement history: %w", err)
		}
	}
	return nil
}
