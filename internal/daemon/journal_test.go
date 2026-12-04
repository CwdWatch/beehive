package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestJournalAppendDecodeAndTornTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.recovery.jsonl")
	records := []any{map[string]any{"activeSessionId": "a", "busy": true}, map[string]any{"activeSessionId": "b", "busy": false}}
	if err := AppendRecords(path, records); err != nil {
		t.Fatal(err)
	}
	torn, err := TailIsTorn(path)
	if err != nil || torn {
		t.Fatalf("complete journal tail: torn=%v err=%v", torn, err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeJournalLines(b)
	if err != nil || len(got) != 2 {
		t.Fatalf("decode: len=%d err=%v", len(got), err)
	}
	var first map[string]any
	if err = json.Unmarshal(got[0], &first); err != nil || first["activeSessionId"] != "a" {
		t.Fatalf("first record: %v err=%v", first, err)
	}
	if err = os.WriteFile(path, []byte("{\"ok\":true}"), 0600); err != nil {
		t.Fatal(err)
	}
	torn, err = TailIsTorn(path)
	if err != nil || !torn {
		t.Fatalf("unterminated final record should be torn: %v %v", torn, err)
	}
}
