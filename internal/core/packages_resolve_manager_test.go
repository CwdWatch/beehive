package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCollectFilesFromPathsIncludesRegularFileEntries(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "custom.data")
	if err := os.WriteFile(file, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	got := collectFilesFromPaths([]string{file, filepath.Join(root, "missing")}, SkillsResource)
	if len(got) != 1 || got[0] != file {
		t.Fatalf("files=%v", got)
	}
}
