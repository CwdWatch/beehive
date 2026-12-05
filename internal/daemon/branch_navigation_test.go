package daemon

import (
	"context"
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

func TestNavigateTreeResumesQueuedWork(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	worker.Core.Store = &SessionFile{
		Header: SessionHeader{ID: "session"},
		Entries: []SessionStoreEntry{
			{ID: "first", Type: "assistant_message"},
			{ID: "second", Type: "assistant_message"},
		},
		byID:   map[string]int{"first": 0, "second": 1},
		LeafID: "second",
	}
	worker.Core.Steering = []QueuedItem{{}}
	stateChanged := worker.stateChanged

	response := worker.HandleNavigateTree(context.Background(), json.RawMessage(`{"targetId":"first"}`))
	if !response.Success {
		t.Fatalf("navigate_tree failed: %v", response.Error)
	}
	if worker.Core.QueuedInputSuspended {
		t.Fatal("navigation left queued input suspended")
	}
	if len(worker.Core.Steering) != 1 {
		t.Fatal("navigation dropped queued steering input")
	}
	select {
	case <-stateChanged:
	default:
		t.Fatal("navigation did not wake the worker after releasing its queue pause")
	}
}
