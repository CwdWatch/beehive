package daemon

import (
	"encoding/json"
	"testing"
)

func TestHandleAttachRejectsUncreatedSession(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	response := w.HandleAttach(json.RawMessage(`{"clientId":"client"}`))
	if response.Success || response.Type != "attach" || response.Error == nil || *response.Error != "Session is still initializing" {
		t.Fatalf("unexpected attach response: %#v", response)
	}
}

func TestHandleDetachReleasesOnlyItsConnectionRetention(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.AttachedClientIDs = []string{"shared"}
	w.attachments["one"] = []string{"shared"}
	w.attachments["two"] = []string{"shared"}
	response := w.HandleDetach(json.RawMessage(`{"clientId":"shared","connectionToken":"one"}`))
	if !response.Success || response.Type != "detach" {
		t.Fatalf("unexpected detach response: %#v", response)
	}
	if len(w.Core.AttachedClientIDs) != 1 || w.Core.AttachedClientIDs[0] != "shared" {
		t.Fatalf("shared attachment released early: %v", w.Core.AttachedClientIDs)
	}
	if _, ok := w.attachments["one"]; ok {
		t.Fatal("detached connection retention remains")
	}
}

func TestHandleDetachReleasesClientLeases(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	question, started := w.sideQuestions.Start("question", "client")
	if !started {
		t.Fatal("side question did not start")
	}
	w.inputPauses.Acquire("active", "client", "lease")
	response := w.HandleDetach(json.RawMessage(`{"clientId":"client"}`))
	if !response.Success {
		t.Fatalf("detach failed: %#v", response)
	}
	select {
	case <-question.Done():
	case <-context.Background().Done():
		t.Fatal("unreachable")
	}
	if w.inputPauses.Paused() {
		t.Fatal("detach retained an input pause")
	}
}
