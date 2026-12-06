package core

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestFreshCaptureDoesNotShareResultSlices(t *testing.T) {
	dir := t.TempDir()
	cfg := KernelSnapshotConfig{Path: filepath.Join(dir, "state"), ManifestPath: filepath.Join(dir, "manifest")}
	for _, path := range []string{cfg.Path, cfg.ManifestPath} {
		if err := os.WriteFile(path, []byte("snapshot"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	i := NewInner(KernelManagerOptions{Snapshot: &cfg})
	pruned := []string{"removed"}
	result := SnapshotResult{Saved: []string{"saved"}, Skipped: []SnapshotSkip{{Name: "skipped", Reason: "reason"}}, Pruned: &pruned, Path: cfg.Path}
	i.recordCaptureFreshness(cfg, result, 0, 0, 0)
	result.Saved[0] = "changed"
	result.Skipped[0].Name = "changed"
	pruned[0] = "changed"
	want := SnapshotResult{Saved: []string{"saved"}, Skipped: []SnapshotSkip{{Name: "skipped", Reason: "reason"}}, Path: cfg.Path}
	got := i.freshCapture(false)
	if got == nil || !reflect.DeepEqual(*got, want) {
		t.Fatalf("first fresh capture = %#v, want %#v", got, want)
	}
	got.Saved[0] = "changed again"
	got.Skipped[0].Name = "changed again"
	got = i.freshCapture(false)
	if got == nil || !reflect.DeepEqual(*got, want) {
		t.Fatalf("second fresh capture = %#v, want %#v", got, want)
	}
	if (*i.guarded.captureFreshness.result.Pruned)[0] != "removed" {
		t.Fatal("cached pruned names share caller slice")
	}
}
