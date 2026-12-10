package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestSupervisorStopsBeforeAdoptionOnImportFailure(t *testing.T) {
	home := t.TempDir()
	sentinel := errors.New("test import failure")
	db.RegisterImporter(db.Importer{Area: "zz_test_supervisor_failure", Run: func(ctx context.Context, dir string, d *db.DB) error {
		if dir == home {
			return sentinel
		}
		return nil
	}})
	socket := filepath.Join(home, "daemon.sock")
	_, err := NewSupervisor(SupervisorOptions{AgentDir: home, SocketPath: socket})
	if !errors.Is(err, sentinel) || !strings.Contains(err.Error(), "import legacy database state") {
		t.Fatalf("NewSupervisor() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "daemon-workers")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("supervisor state created before import: %v", err)
	}
}
