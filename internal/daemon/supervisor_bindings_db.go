package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/csmoke66/beehive/internal/db"
)

const supervisorBindingsArea = "supervisor_bindings"

func init() {
	db.Register(db.Migration{Area: supervisorBindingsArea, Version: 1, SQL: `
 CREATE TABLE supervisor_configs (socket_path TEXT PRIMARY KEY, default_session_dir TEXT);
 CREATE TABLE supervisor_bindings (socket_path TEXT NOT NULL, selector TEXT NOT NULL, active_id TEXT NOT NULL, session_id TEXT, session_file TEXT, PRIMARY KEY(socket_path, selector));
 CREATE INDEX supervisor_bindings_identity ON supervisor_bindings(socket_path, session_file, session_id);`})
	db.RegisterImporter(db.Importer{Area: supervisorBindingsArea, Run: importSupervisorBindings})
}

func importSupervisorBindings(ctx context.Context, home string, d *db.DB) error {
	paths, err := filepath.Glob(filepath.Join(home, "daemon-workers", "*", SupervisorConfigFileName))
	if err != nil {
		return err
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var config PersistedSupervisorConfig
		if err := json.Unmarshal(data, &config); err != nil {
			return fmt.Errorf("decode %s: %w", path, err)
		}
		if config.Version != 1 || config.SocketPath == "" {
			return fmt.Errorf("invalid supervisor config %s", path)
		}
		err = d.Tx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO supervisor_configs(socket_path,default_session_dir) VALUES (?,?)`, config.SocketPath, config.DefaultSessionDir); err != nil {
				return err
			}
			for selector, b := range config.Bindings {
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO supervisor_bindings(socket_path,selector,active_id,session_id,session_file) VALUES (?,?,?,?,?)`, config.SocketPath, selector, b.ActiveSessionID, b.SessionID, b.SessionFile); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		dest := filepath.Join(db.LegacyDir(home, supervisorBindingsArea), filepath.Base(filepath.Dir(path)), SupervisorConfigFileName)
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return err
		}
		if err := os.Rename(path, dest); err != nil {
			return err
		}
	}
	return nil
}

func loadSupervisorBindings(d *db.DB, socket string) (map[string]sessionBinding, error) {
	rows, err := d.Query(`SELECT selector, active_id, session_id, session_file FROM supervisor_bindings WHERE socket_path = ?`, socket)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bindings := map[string]sessionBinding{}
	for rows.Next() {
		var selector string
		var b sessionBinding
		if err := rows.Scan(&selector, &b.ActiveSessionID, &b.SessionID, &b.SessionFile); err != nil {
			return nil, err
		}
		bindings[selector] = b
	}
	return bindings, rows.Err()
}

func supervisorSessionDir(home, socket string) (*string, error) {
	d, err := db.OpenHome(home)
	if err != nil {
		return nil, err
	}
	var dir *string
	err = d.QueryRow(`SELECT default_session_dir FROM supervisor_configs WHERE socket_path = ?`, socket).Scan(&dir)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return dir, err
}
