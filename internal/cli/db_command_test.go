package cli

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestDBImportCommandRunsImporters(t *testing.T) {
	home := t.TempDir()
	t.Setenv(EnvAgentDir, home)
	t.Setenv(EnvDaemonSocket, filepath.Join(home, "daemon.sock"))
	called := false
	db.RegisterImporter(db.Importer{Area: "test_cli_import", Run: func(ctx context.Context, dir string, d *db.DB) error {
		if dir == home {
			called = true
		}
		return nil
	}})
	if code := runDBCommand([]string{"import"}); code != 0 || !called {
		t.Fatalf("exit=%d importer called=%v", code, called)
	}
}
