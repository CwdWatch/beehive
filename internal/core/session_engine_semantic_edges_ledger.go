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
	"github.com/csmoke66/beehive/internal/types"
)

func init() {
	db.Register(db.Migration{Area: "semantic_edges", Version: 1, SQL: `
 CREATE TABLE semantic_edge_events (id INTEGER PRIMARY KEY, ledger_path TEXT NOT NULL, payload TEXT NOT NULL);
 CREATE INDEX semantic_edge_events_ledger ON semantic_edge_events (ledger_path, id);
 CREATE TABLE semantic_edge_imports (ledger_path TEXT PRIMARY KEY);`})
	db.RegisterImporter(db.Importer{Area: "semantic_edges", Run: importSemanticEdges})
}

func semanticEdgeDB(home string) (*db.DB, error) {
	if home == "" {
		var ok bool
		home, ok = types.AgentDir()
		if !ok {
			return nil, fmt.Errorf("agent directory not found")
		}
	}
	return db.OpenHome(home)
}

// ReadSemanticEdgeLedger reads the ordered events for a ledger.
func ReadSemanticEdgeLedger(path string) ([]json.RawMessage, bool, error) {
	return readSemanticEdgeLedger("", path)
}

func readSemanticEdgeLedger(home, path string) ([]json.RawMessage, bool, error) {
	d, err := semanticEdgeDB(home)
	if err != nil {
		return nil, false, err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return nil, false, err
	}
	rows, err := d.Query(`SELECT payload FROM semantic_edge_events WHERE ledger_path = ? ORDER BY id`, path)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []json.RawMessage
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			return nil, false, err
		}
		out = append(out, json.RawMessage(payload))
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return out, len(out) != 0, nil
}

// AppendSemanticEdgeLedger atomically appends an event.
func AppendSemanticEdgeLedger(path string, event any) error {
	return appendSemanticEdgeLedger("", path, event)
}

func appendSemanticEdgeLedger(home, path string, event any) error {
	b, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("semantic-edge event not serializable: %w", err)
	}
	d, err := semanticEdgeDB(home)
	if err != nil {
		return err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return err
	}
	_, err = d.Exec(`INSERT INTO semantic_edge_events (ledger_path, payload) VALUES (?, ?)`, path, string(b))
	return err
}

func importSemanticEdges(ctx context.Context, home string, d *db.DB) error {
	root := filepath.Join(home, "session-artifacts")
	_, err := os.Stat(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var paths []string
	err = d.Tx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO semantic_edge_events (ledger_path, payload) VALUES (?, ?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		return filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() || entry.Name() != SemanticEdgesLedgerFilename {
				return nil
			}
			path, err := filepath.Abs(path)
			if err != nil {
				return err
			}
			paths = append(paths, path)
			result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO semantic_edge_imports (ledger_path) VALUES (?)`, path)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil || n == 0 {
				return err
			}
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			lines := strings.Split(string(content), "\n")
			// An unterminated final row was never committed by the old ledger.
			lines = lines[:len(lines)-1]
			for i, line := range lines {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				if !json.Valid([]byte(line)) {
					return fmt.Errorf("corrupt semantic-edge ledger %s line %d", path, i+1)
				}
				if _, err := stmt.ExecContext(ctx, path, line); err != nil {
					return err
				}
			}
			return nil
		})
	})
	if err != nil {
		return err
	}
	for _, path := range paths {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		dest := filepath.Join(db.LegacyDir(home, "semantic_edges"), "session-artifacts", rel)
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return err
		}
		if err := os.Rename(path, dest); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
