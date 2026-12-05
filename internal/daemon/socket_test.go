//go:build !windows

package daemon

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

func TestPrepareSocketPathRemovesStaleSocketAndPreservesLiveSocket(t *testing.T) {
	dir := t.TempDir()
	stalePath := filepath.Join(dir, "stale.sock")
	boundPath := filepath.Join(dir, "bound.sock")
	stale, err := types.BindTransport(boundPath)
	if err != nil {
		t.Fatal(err)
	}
	defer stale.Close()
	// Leave the socket inode behind when the listener unlinks its original path.
	if err := os.Rename(boundPath, stalePath); err != nil {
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
	live, err := types.BindTransport(livePath)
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
