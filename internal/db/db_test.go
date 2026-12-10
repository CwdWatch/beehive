package db

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func TestOpenMigratesOnceAndTxRollsBack(t *testing.T) {
	Register(Migration{Area: "dbtest", Version: 1, SQL: `CREATE TABLE dbtest_items (id TEXT PRIMARY KEY)`})
	path := filepath.Join(t.TempDir(), FileName)
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	err = d.Tx(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO dbtest_items VALUES ('a')`); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Tx error = %v", err)
	}
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM dbtest_items`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rolled back rows = %d, %v", n, err)
	}
	var mode string
	if err := d.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode = %q, %v", mode, err)
	}
	if err := d.migrate(context.Background()); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
}
