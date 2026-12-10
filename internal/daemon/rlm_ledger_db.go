package daemon

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/db"
)

func init() {
	db.Register(db.Migration{Area: "ledger_events", Version: 1, SQL: `
 CREATE TABLE rlm_ledger_events (id INTEGER PRIMARY KEY, ledger_key TEXT NOT NULL, payload TEXT NOT NULL);
 CREATE INDEX rlm_ledger_events_key ON rlm_ledger_events(ledger_key, id);
 CREATE TABLE rlm_ledger_imports (ledger_key TEXT PRIMARY KEY);
 CREATE TABLE rlm_subagent_display (session_dir TEXT PRIMARY KEY, status TEXT NOT NULL, payload TEXT NOT NULL);
 CREATE TABLE rlm_legacy_registry_sources (source TEXT PRIMARY KEY, payload TEXT NOT NULL);
 CREATE TABLE rlm_legacy_registry (parent TEXT NOT NULL, child_id TEXT NOT NULL, payload TEXT NOT NULL, PRIMARY KEY(parent,child_id));
 `})
	db.RegisterImporter(db.Importer{Area: "ledger_events", Run: importLedgerEvents})
	db.RegisterImporter(db.Importer{Area: "ledger_old_registry", Run: importOldRegistries})
}

type ledgerQuery interface {
	Query(string, ...any) (*sql.Rows, error)
}

func readLedgerRows(q ledgerQuery, path string) ([]ReplayLedgerEdge, []error, error) {
	rows, err := q.Query(`SELECT payload FROM rlm_ledger_events WHERE ledger_key = ? ORDER BY id`, filepath.Base(path))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var data []byte
	count := 0
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return nil, nil, err
		}
		count++
		if count > RLM_LEDGER_MAX_RECORDS {
			return nil, nil, fmt.Errorf("RLM ledger exceeds record limit")
		}
		if len(data)+len(line)+1 > RLM_LEDGER_MAX_BYTES {
			return nil, nil, fmt.Errorf("RLM ledger exceeds size limit")
		}
		data = append(data, line...)
		data = append(data, '\n')
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	edges, errs := ReplayLedger(data)
	return edges, errs, nil
}

func importLedgerEvents(ctx context.Context, home string, d *db.DB) error {
	source := filepath.Join(home, RLM_LEDGER_DIR)
	entries, err := os.ReadDir(source)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	dest := filepath.Join(db.LegacyDir(home, "ledger_events"), RLM_LEDGER_DIR)
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".jsonl" {
			continue
		}
		path := filepath.Join(source, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		err = d.Tx(ctx, func(tx *sql.Tx) error {
			result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO rlm_ledger_imports (ledger_key) VALUES (?)`, entry.Name())
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil || n == 0 {
				return err
			}
			stmt, err := tx.PrepareContext(ctx, `INSERT INTO rlm_ledger_events (ledger_key,payload) VALUES (?,?)`)
			if err != nil {
				return err
			}
			defer stmt.Close()
			scanner := bufio.NewScanner(strings.NewReader(string(data)))
			scanner.Buffer(make([]byte, 4096), RLM_LEDGER_MAX_BYTES)
			for scanner.Scan() {
				if strings.TrimSpace(scanner.Text()) == "" {
					continue
				}
				if _, err := stmt.ExecContext(ctx, entry.Name(), scanner.Text()); err != nil {
					return err
				}
			}
			return scanner.Err()
		})
		if err != nil {
			return err
		}
		if err := os.MkdirAll(dest, 0700); err != nil {
			return err
		}
		if err := os.Rename(path, filepath.Join(dest, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}
