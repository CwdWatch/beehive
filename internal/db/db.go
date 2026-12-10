// Package db owns Beehive's SQLite database: opening it with durable
// settings, applying each area's schema migrations, and running
// transactions. Every process (daemon, workers, kernels) opens the same file;
// SQLite's WAL mode serializes writers across processes.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

// FileName is the database file inside the Beehive home directory.
const FileName = "beehive.db"

// Migration is one schema step of an area. Versions start at 1 and are
// applied in order inside a transaction; applied steps never change.
type Migration struct {
	Area    string
	Version int
	SQL     string
}

var (
	registryMu sync.Mutex
	registry   []Migration
)

// Register adds an area's migrations. Areas call it from init.
func Register(migrations ...Migration) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry = append(registry, migrations...)
}

// DB is an open Beehive database.
type DB struct {
	*sql.DB
	Path string
}

var (
	openMu sync.Mutex
	opened = map[string]*DB{}
)

// Open returns the process-wide handle for the database at path, creating
// the file and applying pending migrations on first use.
func Open(path string) (*DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	openMu.Lock()
	defer openMu.Unlock()
	if d, ok := opened[abs]; ok {
		return d, nil
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		return nil, err
	}
	dsn := "file:" + abs + "?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(30000)&_txlock=immediate"
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	d := &DB{DB: sqlDB, Path: abs}
	if err := d.migrate(context.Background()); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("migrate %s: %w", abs, err)
	}
	opened[abs] = d
	return d, nil
}

// OpenHome opens the database in the given Beehive home directory.
func OpenHome(home string) (*DB, error) {
	return Open(filepath.Join(home, FileName))
}

// Tx runs fn in one write transaction (BEGIN IMMEDIATE) and commits it, or
// rolls back when fn returns an error.
func (d *DB) Tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}

func (d *DB) migrate(ctx context.Context) error {
	registryMu.Lock()
	steps := append([]Migration(nil), registry...)
	registryMu.Unlock()
	sort.SliceStable(steps, func(i, j int) bool {
		if steps[i].Area != steps[j].Area {
			return steps[i].Area < steps[j].Area
		}
		return steps[i].Version < steps[j].Version
	})
	return d.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (area TEXT NOT NULL, version INTEGER NOT NULL, PRIMARY KEY (area, version))`); err != nil {
			return err
		}
		for _, m := range steps {
			var n int
			if err := tx.QueryRow(`SELECT count(*) FROM schema_migrations WHERE area = ? AND version = ?`, m.Area, m.Version).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				continue
			}
			if _, err := tx.Exec(m.SQL); err != nil {
				return fmt.Errorf("%s v%d: %w", m.Area, m.Version, err)
			}
			if _, err := tx.Exec(`INSERT INTO schema_migrations (area, version) VALUES (?, ?)`, m.Area, m.Version); err != nil {
				return err
			}
		}
		return nil
	})
}

// Placeholders returns "?, ?, ..." with n markers.
func Placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}
