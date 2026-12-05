//go:build !windows

package daemon

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPrepareSocketPathRemovesStaleSocketAndPreservesLiveSocket(t *testing.T) {
	dir := t.TempDir()
	stalePath := filepath.Join(dir, "stale.sock")
	stale, err := net.Listen("unix", stalePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}
	if err := PrepareSocketPath(stalePath); err != nil {
		t.Fatalf("prepare stale socket: %v", err)
	}
	if _, err := os.Lstat(stalePath); !os.IsNotExist(err) {
		t.Fatalf("stale socket still exists: %v", err)
	}

	livePath := filepath.Join(dir, "live.sock")
	live, err := net.Listen("unix", livePath)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	started := time.Now()
	if err := PrepareSocketPath(livePath); err == nil {
		t.Fatal("prepare unexpectedly accepted a live listener")
	}
	if time.Since(started) > time.Second {
		t.Fatal("live listener probe exceeded its bounded deadline")
	}
	if _, err := os.Lstat(livePath); err != nil {
		t.Fatalf("live socket was removed: %v", err)
	}
}
