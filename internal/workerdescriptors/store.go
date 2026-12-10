// Package workerdescriptors stores supervisor worker descriptors and pending identities.
package workerdescriptors

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/db"
)

const area = "worker_descriptors"

func init() {
	db.Register(db.Migration{Area: area, Version: 1, SQL: `CREATE TABLE worker_descriptors (supervisor TEXT NOT NULL, worker_id TEXT NOT NULL, payload TEXT NOT NULL, modified_ns INTEGER NOT NULL, PRIMARY KEY(supervisor,worker_id)); CREATE TABLE worker_identity_pending (supervisor TEXT NOT NULL, worker_id TEXT NOT NULL, payload TEXT NOT NULL, PRIMARY KEY(supervisor,worker_id));`})
	db.RegisterImporter(db.Importer{Area: area, Run: importLegacy})
}
func parts(path string) (string, string, string) {
	dir := filepath.Dir(path)
	return filepath.Dir(filepath.Dir(dir)), filepath.Base(dir), strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
}
func open(path string) (*db.DB, string, string, error) {
	home, s, id := parts(path)
	d, e := db.OpenHome(home)
	return d, s, id, e
}

// Read returns a descriptor payload, or os.ErrNotExist when absent.
func Read(path string) ([]byte, error) {
	d, s, id, e := open(path)
	if e != nil {
		return nil, e
	}
	var value string
	e = d.QueryRow(`SELECT payload FROM worker_descriptors WHERE supervisor=? AND worker_id=?`, s, id).Scan(&value)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, os.ErrNotExist
	}
	return []byte(value), e
}

// Write stores a descriptor payload.
func Write(path string, payload []byte) error {
	d, s, id, e := open(path)
	if e != nil {
		return e
	}
	_, e = d.Exec(`INSERT INTO worker_descriptors VALUES(?,?,?,?) ON CONFLICT(supervisor,worker_id) DO UPDATE SET payload=excluded.payload,modified_ns=excluded.modified_ns`, s, id, string(payload), time.Now().UnixNano())
	return e
}

// Update atomically reads and updates a descriptor.
func Update(path string, fn func([]byte) ([]byte, error)) error {
	d, s, id, e := open(path)
	if e != nil {
		return e
	}
	return d.Tx(context.Background(), func(tx *sql.Tx) error {
		var value string
		if e := tx.QueryRow(`SELECT payload FROM worker_descriptors WHERE supervisor=? AND worker_id=?`, s, id).Scan(&value); e != nil {
			return e
		}
		data, e := fn([]byte(value))
		if e != nil {
			return e
		}
		_, e = tx.Exec(`UPDATE worker_descriptors SET payload=?,modified_ns=? WHERE supervisor=? AND worker_id=?`, string(data), time.Now().UnixNano(), s, id)
		return e
	})
}

// Modified returns the durable modification time of a descriptor.
func Modified(path string) (time.Time, error) {
	d, s, id, e := open(path)
	if e != nil {
		return time.Time{}, e
	}
	var ns int64
	e = d.QueryRow(`SELECT modified_ns FROM worker_descriptors WHERE supervisor=? AND worker_id=?`, s, id).Scan(&ns)
	if errors.Is(e, sql.ErrNoRows) {
		return time.Time{}, os.ErrNotExist
	}
	return time.Unix(0, ns), e
}

// Delete removes a descriptor and its pending identity atomically.
func Delete(path string) error {
	d, s, id, e := open(path)
	if e != nil {
		return e
	}
	return d.Tx(context.Background(), func(tx *sql.Tx) error {
		if _, e := tx.Exec(`DELETE FROM worker_identity_pending WHERE supervisor=? AND worker_id=?`, s, id); e != nil {
			return e
		}
		_, e := tx.Exec(`DELETE FROM worker_descriptors WHERE supervisor=? AND worker_id=?`, s, id)
		return e
	})
}

// Pending reads or writes the independent identity record.
func ReadPending(path string) ([]byte, error) {
	d, s, id, e := open(path)
	if e != nil {
		return nil, e
	}
	var value string
	e = d.QueryRow(`SELECT payload FROM worker_identity_pending WHERE supervisor=? AND worker_id=?`, s, id).Scan(&value)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, os.ErrNotExist
	}
	return []byte(value), e
}
func WritePending(path string, data []byte) error {
	d, s, id, e := open(path)
	if e != nil {
		return e
	}
	_, e = d.Exec(`INSERT INTO worker_identity_pending VALUES(?,?,?) ON CONFLICT(supervisor,worker_id) DO UPDATE SET payload=excluded.payload`, s, id, string(data))
	return e
}
func ClearPending(path string) error {
	d, s, id, e := open(path)
	if e != nil {
		return e
	}
	_, e = d.Exec(`DELETE FROM worker_identity_pending WHERE supervisor=? AND worker_id=?`, s, id)
	return e
}

// Entry identifies a stored descriptor and its last modification time.
type Entry struct {
	Path     string
	Payload  []byte
	Modified time.Time
}

// List returns descriptors for a supervisor, or all supervisors when supervisor is empty.
func List(home, supervisor string) ([]Entry, error) {
	d, e := db.OpenHome(home)
	if e != nil {
		return nil, e
	}
	q := `SELECT supervisor,worker_id,payload,modified_ns FROM worker_descriptors`
	var rows *sql.Rows
	if supervisor != "" {
		rows, e = d.Query(q+` WHERE supervisor=? ORDER BY worker_id`, supervisor)
	} else {
		rows, e = d.Query(q + ` ORDER BY supervisor,worker_id`)
	}
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var result []Entry
	for rows.Next() {
		var s, id, v string
		var ns int64
		if e = rows.Scan(&s, &id, &v, &ns); e != nil {
			return nil, e
		}
		result = append(result, Entry{filepath.Join(home, "daemon-workers", s, id+".json"), []byte(v), time.Unix(0, ns)})
	}
	return result, rows.Err()
}
func importLegacy(ctx context.Context, home string, d *db.DB) error {
	root := filepath.Join(home, "daemon-workers")
	dirs, e := os.ReadDir(root)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	type record struct {
		path, supervisor, id string
		data                 []byte
		modified             int64
		pending              bool
	}
	var records []record
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		files, e := os.ReadDir(filepath.Join(root, dir.Name()))
		if e != nil {
			return e
		}
		for _, f := range files {
			if f.IsDir() {
				continue
			}
			name := f.Name()
			pending := strings.HasSuffix(name, ".identity-pending")
			if !pending && (!strings.HasSuffix(name, ".json") || name == "supervisor-config.json") {
				continue
			}
			path := filepath.Join(root, dir.Name(), name)
			data, e := os.ReadFile(path)
			if e != nil {
				return e
			}
			info, e := f.Info()
			if e != nil {
				return e
			}
			id := strings.TrimSuffix(name, filepath.Ext(name))
			records = append(records, record{path, dir.Name(), id, data, info.ModTime().UnixNano(), pending})
		}
	}
	if e = d.Tx(ctx, func(tx *sql.Tx) error {
		for _, r := range records {
			var e error
			if r.pending {
				_, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO worker_identity_pending VALUES(?,?,?)`, r.supervisor, r.id, string(r.data))
			} else {
				_, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO worker_descriptors VALUES(?,?,?,?)`, r.supervisor, r.id, string(r.data), r.modified)
			}
			if e != nil {
				return e
			}
		}
		return nil
	}); e != nil {
		return e
	}
	for _, r := range records {
		dst := filepath.Join(db.LegacyDir(home, area), r.supervisor, filepath.Base(r.path))
		if e = os.MkdirAll(filepath.Dir(dst), 0700); e != nil {
			return e
		}
		if e = os.Rename(r.path, dst); e != nil {
			return fmt.Errorf("archive %s: %w", r.path, e)
		}
	}
	return nil
}
