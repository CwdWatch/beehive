package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSavedSessionStatusAndModifiedUseExactKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := `{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" +
		`{"type":"session_state","id":"a","timestamp":"t","state":{"status":"archived","Status":"active"}}` + "\n" +
		`{"type":"message","id":"m","timestamp":"t","message":{"role":"user","timestamp":1000,"Timestamp":2000}}` + "\n"
	if err := os.WriteFile(path, []byte(rows), 0600); err != nil {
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
