package core

import (
	"path/filepath"
	"testing"
)

func TestKernelStatePathsMatchLayout(t *testing.T) {
	dir := t.TempDir()
	if got, want := SnapshotPathIn(dir), filepath.Join(dir, "kernel-state.dill"); got != want {
		t.Fatalf("snapshot path %q, want %q", got, want)
	}
	if got, want := ManifestPathIn(dir), filepath.Join(dir, "kernel-state.json"); got != want {
		t.Fatalf("manifest path %q, want %q", got, want)
	}
}
