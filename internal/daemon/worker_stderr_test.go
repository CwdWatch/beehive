package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReadWorkerStderrTailDropsPartialLeadingLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.log")
	contents := strings.Repeat("x", 5000) + "\n"
	if err := os.WriteFile(path, []byte(contents+"last-line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := readWorkerStderrTail(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got, "last-line") || strings.Contains(got, "old-line") {
		t.Fatalf("unexpected tail: %q", got)
	}
}

func TestPruneRetainedPreservesFreshAndKeepsNewest64(t *testing.T) {
	dir := t.TempDir()
	base := time.Now().Add(-time.Hour)
	for i := 0; i < 65; i++ {
		path := filepath.Join(dir, fmt.Sprintf("worker-%02d.stderr.log", i))
		if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		stamp := base.Add(time.Duration(i) * time.Second)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	fresh := filepath.Join(dir, "worker-fresh.stderr.log")
	if err := os.WriteFile(fresh, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	deleted := pruneRetained(dir, fresh, workerStderrLogName)
	if deleted != 1 {
		t.Fatalf("deleted %d, want 1", deleted)
	}
	if _, err := os.Stat(filepath.Join(dir, "worker-00.stderr.log")); !os.IsNotExist(err) {
		t.Fatalf("oldest log remains: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("fresh log removed: %v", err)
	}
}
