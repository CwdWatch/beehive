package daemon

import (
	"encoding/json"
	"testing"
)

func TestPrepareSessionForkAtMessageAndBeforeMessage(t *testing.T) {
	message := json.RawMessage(`{"role":"user","content":"continue from here"}`)
	store := &SessionFile{
		Header:  SessionHeader{ID: "source", CWD: "/tmp"},
		Entries: []SessionStoreEntry{{ID: "user-1", Type: "message", Fields: map[string]json.RawMessage{"message": message}}},
		byID:    map[string]int{"user-1": 0}, LeafID: "user-1",
	}
	before, text, err := PrepareSessionFork(store, "user-1", "before", "")
	if err != nil {
		t.Fatal(err)
	}
	if text == nil || *text != "continue from here" || len(before.Entries) != 0 {
		t.Fatalf("before-message fork = (%+v, %v), want empty branch and selected text", before, text)
	}
	at, text, err := PrepareSessionFork(store, "user-1", "at", "")
	if err != nil {
		t.Fatal(err)
	}
	if text != nil || len(at.Entries) != 1 || at.LeafID != "user-1" {
		t.Fatalf("at-message fork = (%+v, %v), want selected message as leaf and no replay text", at, text)
	}
	if len(store.Entries) != 1 || store.LeafID != "user-1" {
		t.Fatal("preparing a fork mutated the source store")
	}
}

func TestPrepareSessionForkRejectsNonUserReplayTarget(t *testing.T) {
	store := &SessionFile{Header: SessionHeader{ID: "source"}, Entries: []SessionStoreEntry{{ID: "tool-1", Type: "tool_call"}}, byID: map[string]int{"tool-1": 0}, LeafID: "tool-1"}
	if _, _, err := PrepareSessionFork(store, "tool-1", "before", ""); err == nil {
		t.Fatal("a non-user entry cannot be forked by replaying its text")
	}
}
