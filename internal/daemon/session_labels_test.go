package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSessionLabelClearSerialization(t *testing.T) {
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
	id, err := store.AppendLabelChange("m", nil)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := store.Entry(id)
	if !ok {
		t.Fatal("clear entry missing")
	}
	if _, exists := entry.Fields["label"]; exists {
		t.Fatalf("clear entry contains label: %s", entry.Fields["label"])
	}
	reopened, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := NewLabelState(reopened.Entries).Labels["m"]; exists {
		t.Fatal("label survived clear after reload")
	}

	// Older transcripts can contain an explicit null clear.
	legacy := append([]SessionStoreEntry(nil), reopened.Entries...)
	legacy[len(legacy)-1].Fields = map[string]json.RawMessage{"targetId": json.RawMessage(`"m"`), "label": json.RawMessage("null")}
	if _, exists := NewLabelState(legacy).Labels["m"]; exists {
		t.Fatal("legacy null did not clear label")
	}
}
