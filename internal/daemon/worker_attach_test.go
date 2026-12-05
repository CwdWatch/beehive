package daemon

import (
	"context"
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

func TestAttachInputsCaptureSharesCoreAndLiveEngineValues(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.CWD = "/workspace"
	if _, ok := w.userBash.Claim(); !ok {
		t.Fatal("user bash claim failed")
	}
	defer w.userBash.Release()

	captured := w.attachInputsCapture(nil)
	if captured.core.ActiveSessionID != captured.summary.Core.ActiveSessionID || captured.core.CWD != captured.summary.Core.CWD {
		t.Fatalf("summary and connection core snapshots differ: %#v %#v", captured.core, captured.summary.Core)
	}
	if !captured.connection.isBashRunning || !captured.summary.BashRunning {
		t.Fatalf("bash state was not captured consistently: %#v", captured)
	}
	if captured.connection.thinkingLevel != captured.summary.ThinkingLevel {
		t.Fatalf("thinking level differs between captures: %q %q", captured.connection.thinkingLevel, captured.summary.ThinkingLevel)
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
