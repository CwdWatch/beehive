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

func TestNotReadyWorkerErrorFormatsStderrLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.log")
	if err := os.WriteFile(path, []byte("first\r\nsecond\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got := notReadyWorkerError(fmt.Errorf("not ready"), path).Error()
	want := fmt.Sprintf("not ready\n\nsession worker stderr (%s):\n  first\n  second", path)
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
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

// A relaunch used to truncate the log, destroying the crash or hang dump of the previous run.
func TestOpenWorkerStderrKeepsPreviousRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "worker-w.stderr.log")
	first, err := openWorkerStderr(path)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = first.WriteString("goroutine dump\n")
	_ = first.Close()
	second, err := openWorkerStderr(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = second.Close()
	previous, err := os.ReadFile(filepath.Join(filepath.Dir(path), "worker-w.prev.stderr.log"))
	if err != nil || string(previous) != "goroutine dump\n" {
		t.Fatalf("previous log = %q, %v", previous, err)
	}
}
