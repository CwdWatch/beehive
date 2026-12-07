package daemon

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSessionInfoUndatedHeaderWithPreEpochMtime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	header := `{"type":"session","id":"test","timestamp":"invalid","cwd":"/synthetic"}` + "\n"
	if err := os.WriteFile(path, []byte(header), 0600); err != nil {
		t.Fatal(err)
	}
	beforeEpoch := time.Unix(-1, 0)
	if err := os.Chtimes(path, beforeEpoch, beforeEpoch); err != nil {
		t.Fatal(err)
	}
	info, ok := ReadSessionInfo(path)
	if !ok {
		t.Fatal("session not read")
	}
	if info.Modified != "" {
		t.Fatalf("modified = %q; want empty for unavailable timestamp", info.Modified)
	}
}
