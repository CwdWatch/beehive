//go:build !windows

package types

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPlatformProcessAndSocketIdentity(t *testing.T) {
	pid := uint32(os.Getpid())
	if !IsProcessAlive(pid) {
		t.Fatal("current process reported dead")
	}
	if ProcessStartID(pid) == nil {
		t.Fatal("current process start identity missing")
	}
	if IsProcessAlive(0) {
		t.Fatal("pid zero reported alive")
	}
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	if e := os.WriteFile(a, []byte("x"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(b, []byte("x"), 0600); e != nil {
		t.Fatal(e)
	}
	first := SocketIdentityAt(a)
	if first == nil || SocketIdentityAt(a).Ino != first.Ino {
		t.Fatal("identity missing or unstable")
	}
	if *first == *SocketIdentityAt(b) {
		t.Fatal("different files have identical identity")
	}
	if SocketIdentityAt(filepath.Join(dir, "missing")) != nil {
		t.Fatal("missing path has identity")
	}
}
