package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOrphanJournalPersistsCurrentProcessIdentity(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	path := filepath.Join(home, "daemon-workers", "journal.orphans.jsonl")
	t.Setenv(OrphanProcessJournalEnv, path)
	pid := os.Getpid()
	RecordOrphanProcessState(pid, true)
	rows, err := ReadActiveOrphanProcesses(home, path, int64(pid))
	if err != nil || len(rows) != 1 || rows[0].PID != pid || rows[0].ProcessStartID == nil {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	RecordOrphanProcessState(pid, false)
	rows, err = ReadActiveOrphanProcesses(home, path, int64(pid))
	if err != nil || len(rows) != 0 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("legacy file created: %v", err)
	}
}
