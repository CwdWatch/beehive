package daemon

import (
	"context"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
	"path/filepath"
	"testing"
)

func TestSavedSessionStatusAndModifiedUseExactKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := `{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" +
		`{"type":"session_state","id":"a","timestamp":"t","state":{"status":"archived","Status":"active"}}` + "\n" +
		`{"type":"message","id":"m","timestamp":"t","message":{"role":"user","timestamp":1000,"Timestamp":2000}}` + "\n"
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(rows), "\n")
	if err := transcripts.Replace(context.Background(), core.SessionIDFromRef(path), lines[0], lines[1:]); err != nil {
		t.Fatal(err)
	}
	info, ok := ReadSessionInfo(path)
	if !ok {
		t.Fatal("missing session")
	}
	row := SavedSessionSummary(info)
	if row["lifecycle"] != "archived" || row["modified"] != "1970-01-01T00:00:01.000Z" {
		t.Fatalf("row = %#v", row)
	}
}
