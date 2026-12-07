package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLabelStateEmptyAndMissingTargets(t *testing.T) {
	state := NewLabelState(nil)
	state.Record(SessionStoreEntry{Type: "label", Timestamp: "first", Fields: map[string]json.RawMessage{
		"targetId": json.RawMessage(`""`), "label": json.RawMessage(`"empty target"`),
	}})
	state.Record(SessionStoreEntry{Type: "label", Timestamp: "second", Fields: map[string]json.RawMessage{
		"label": json.RawMessage(`"missing target"`),
	}})
	if got := state.Labels[""]; got != "empty target" || state.Timestamps[""] != "first" {
		t.Fatalf("empty target label = %q, timestamp = %q", got, state.Timestamps[""])
	}
	state.Record(SessionStoreEntry{Type: "label", Fields: map[string]json.RawMessage{
		"targetId": json.RawMessage(`""`), "label": json.RawMessage(`null`),
	}})
	if _, ok := state.Labels[""]; ok {
		t.Fatal("null label did not clear empty target")
	}
}

func TestSessionLabelAppendFieldOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	data := `{"type":"session","id":"s","timestamp":"t","cwd":"/"}` + "\n" + `{"type":"message","id":"m","timestamp":"t","message":{"role":"user","content":"hi"}}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	label := "checkpoint"
	if _, err = store.AppendLabelChange("m", &label); err != nil {
		t.Fatal(err)
	}
	if _, err = store.AppendLabelChange("m", nil); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(saved)), "\n")
	for i, suffix := range []string{`"targetId":"m","label":"checkpoint"}`, `"targetId":"m","label":null}`} {
		if !strings.HasSuffix(lines[len(lines)-2+i], suffix) {
			t.Fatalf("label entry = %s; want suffix %s", lines[len(lines)-2+i], suffix)
		}
	}
}
