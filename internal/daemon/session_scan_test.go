package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSavedSessionScanRejectsInvalidUTF8Header(t *testing.T) {
	dir := t.TempDir()
	header := []byte("{\"type\":\"session\",\"id\":\"corrupt\",\"timestamp\":\"2026-01-01T00:00:00.000Z\",\"cwd\":\"/bad\xff\"}\n")
	if err := os.WriteFile(filepath.Join(dir, "corrupt.jsonl"), header, 0600); err != nil {
		t.Fatal(err)
	}
	if got := listSessions(dir); len(got) != 0 {
		t.Fatalf("listed a session with a corrupted header: %#v", got)
	}
}
