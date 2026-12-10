package daemon

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestWorkerQueueProvenance(t *testing.T) {
	item := QueuedItem{Policy: TurnInjected, CustomMessage: json.RawMessage(`{"customType":"goal_context"}`)}
	if !isGoalContextItem(item) || !isInjectedPromptItem(item) {
		t.Fatal("goal context should be an injected prompt")
	}
	item.CustomMessage = json.RawMessage(`{"customType":"inbox_notice"}`)
	if !isInboxNoticeItem(item) || isInjectedPromptItem(item) {
		t.Fatal("inbox notice must keep its own provenance")
	}
	item.CustomMessage = json.RawMessage(`{"customType":"rlm_child_failure"}`)
	if isInjectedPromptItem(item) {
		t.Fatal("child status must keep its own provenance")
	}
}

func TestWorkerStateFacade(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	if w.Snapshot().ActiveSessionID != "active" {
		t.Fatal("worker did not initialize session state")
	}
	setCreatedForTest(w)
	if response := w.HandleQueue(json.RawMessage(`{"message":"hello"}`), LaneSteering); !response.Success {
		t.Fatal(response.Error)
	}
	snapshot := w.Snapshot()
	if len(snapshot.steeringItems()) != 1 || snapshot.steeringItems()[0].Message != "hello" {
		t.Fatalf("unexpected snapshot: %#v", snapshot.steeringItems())
	}
	snapshot.steeringItems()[0].Message = "changed"
	if w.Snapshot().steeringItems()[0].Message != "hello" {
		t.Fatal("snapshot shares the live queue backing array")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := w.WaitIdle(ctx); err == nil {
		t.Fatal("non-idle worker unexpectedly passed wait")
	}
	if err := w.SetCompacting(true); err != nil {
		t.Fatal(err)
	}
	if err := w.SetCompacting(false); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerIdleAndRegistrationDoNotWaitForCoreMutex(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	h := &RegistrationHandle{signals: make(chan struct{}, 1), retired: make(chan struct{})}
	release := w.holdSessionLoopForTest(t)
	defer release()
	done := make(chan error, 1)
	go func() {
		w.SetRegistration(h)
		w.SessionCreated("durable")
		done <- w.WaitIdle(context.Background())
	}()
	select {
	case err := <-done:
		release()
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		release()
		<-done
		t.Fatal("idle or registration waited for the busy session loop")
	}
	if id := h.currentSessionID(); id == nil || *id != "durable" {
		t.Fatalf("unexpected durable session ID: %v", id)
	}
}

func TestWorkerConnectionLifecycleAndRegistration(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	sinkA := NewConnectionSink(1)
	sinkB := NewConnectionSink(1)
	if !w.RegisterConnection("a", sinkA) || !w.RegisterConnection("b", sinkB) {
		t.Fatal("connection registration rejected")
	}
	if !w.RetainSessionClients("a", []string{"shared", "only-a"}) || !w.RetainSessionClients("b", []string{"shared"}) {
		t.Fatal("client attachment registration rejected")
	}
	w.ReleaseConnection("a")
	if len(w.attachedClients) != 1 || w.attachedClients[0] != "shared" {
		t.Fatalf("shared attachment released too early: %v", w.attachedClients)
	}
	sinkA.mu.Lock()
	closed := sinkA.closed
	sinkA.mu.Unlock()
	if !closed {
		t.Fatal("released connection sink remains open")
	}
	if w.RegisterConnection("a", NewConnectionSink(1)) {
		t.Fatal("released token was reused")
	}
	w.ReleaseConnection("b")
	if len(w.attachedClients) != 0 {
		t.Fatalf("attachments remain after final release: %v", w.attachedClients)
	}
	h := &RegistrationHandle{signals: make(chan struct{}, 1), retired: make(chan struct{})}
	w.SetRegistration(h)
	w.SessionCreated("durable")
	select {
	case <-h.signals:
	default:
		t.Fatal("session creation did not signal registration")
	}
	if id := h.currentSessionID(); id == nil || *id != "durable" {
		t.Fatalf("unexpected durable session ID: %v", id)
	}
	w.ClaimSupervisor()
	w.ClaimSupervisor()
	w.ReleaseSupervisor()
	if w.SupervisorClaims() != 1 {
		t.Fatalf("unexpected supervisor claim count: %d", w.SupervisorClaims())
	}
}
