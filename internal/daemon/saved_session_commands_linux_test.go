//go:build linux

package daemon

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestCaptureSavedSessionDeleteDoesNotReadFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	captured := make(chan savedSessionDeleteCapture, 1)
	go func() { captured <- captureSavedSessionDelete(path, nil) }()
	select {
	case got := <-captured:
		if !got.child || got.canonicalPath == "" || got.usage != nil {
			t.Fatalf("capture = %#v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("delete capture blocked while inspecting a FIFO")
	}
}
