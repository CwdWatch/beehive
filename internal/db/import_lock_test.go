package db

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestImportHoldsExclusiveLock(t *testing.T) {
	home := t.TempDir()
	d, err := OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	called := false
	RegisterImporter(Importer{Area: "test_import_lock", Run: func(ctx context.Context, dir string, d *DB) error {
		if dir != home {
			return nil
		}
		called = true
		f, err := os.OpenFile(filepath.Join(home, FileName+".import.lock"), os.O_RDWR, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
			return errors.New("import lock not held")
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		return nil
	}})
	areas, err := d.ImportLegacyAreas(context.Background(), home)
	if err != nil {
		t.Fatal(err)
	}
	if !called || len(areas) == 0 || areas[len(areas)-1] != "test_import_lock" {
		t.Fatalf("called=%v areas=%v", called, areas)
	}
}
