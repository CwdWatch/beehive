package core

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

func TestWindowSnapshotSaveRespectsUmask(t *testing.T) {
	if os.Getenv("BEEHIVE_CACHE_UMASK_TEST") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestWindowSnapshotSaveRespectsUmask$")
		cmd.Env = append(os.Environ(), "BEEHIVE_CACHE_UMASK_TEST=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("child: %v\n%s", err, out)
		}
		return
	}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	syscall.Umask(0077 | 0200)
	snapshot := windowSnapshot{Version: windowSnapshotVersion}
	if err := saveWindowSnapshot(path, snapshot); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(cachePath(path))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0400 {
		t.Fatalf("cache mode = %04o, want 0400", got)
	}
	data, err := os.ReadFile(cachePath(path))
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, want) {
		t.Fatalf("cache = %q, want %q", data, want)
	}
}
