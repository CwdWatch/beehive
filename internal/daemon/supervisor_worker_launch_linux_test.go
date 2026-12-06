package daemon

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestResolveWorkerCreateCWDSkipsFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		path *string
		cwd  string
		err  error
	}
	resolved := make(chan result, 1)
	go func() {
		p, dir, err := ResolveWorkerCreateCWD(&path, nil)
		resolved <- result{path: p, cwd: dir, err: err}
	}()
	select {
	case got := <-resolved:
		if got.err != nil || got.path == nil || *got.path != path || got.cwd != cwd {
			t.Fatalf("resolved = %+v, want path %q and cwd %q", got, path, cwd)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("create planning did not return without a FIFO writer")
	}
}
