package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestCronImporterRejectsCorruptFile(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "session-artifacts", "session", SessionScheduledJobsFilename)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"jobs":[{"id":"bad"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := importCronFiles(context.Background(), home, d); err == nil {
		t.Fatal("corrupt legacy file was accepted")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
