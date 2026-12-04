package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadWorkerStderrTailDropsPartialLeadingLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.log")
	contents := strings.Repeat("old-line\n", 600)
	if err := os.WriteFile(path, []byte(contents+"last-line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := readWorkerStderrTail(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got, "last-line") || strings.Contains(got, "old-line") {
		t.Fatalf("unexpected tail: %q", got)
	}
}
