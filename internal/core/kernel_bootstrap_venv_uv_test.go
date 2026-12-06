package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureUVSkipsNonExecutableFile(t *testing.T) {
	first, second, project := t.TempDir(), t.TempDir(), t.TempDir()
	for path, mode := range map[string]os.FileMode{filepath.Join(first, "uv"): 0600, filepath.Join(second, "uv"): 0700} {
		if err := os.WriteFile(path, nil, mode); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", first+string(os.PathListSeparator)+second)
	got, err := EnsureUV(&project)
	if err != nil || got.Executable != filepath.Join(second, "uv") {
		t.Fatalf("EnsureUV = %v, %v", got, err)
	}
}
