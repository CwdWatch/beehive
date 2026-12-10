package daemon

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

type shutdownAdmissionEngine struct {
	*ScriptedEngine
	called chan struct{}
}

func (e *shutdownAdmissionEngine) RunPrompt(context.Context, PromptRequest, func(EngineEvent) bool) error {
	close(e.called)
	return nil
}

func TestShutdownAfterPickupBeforeTurnCancellationInstallation(t *testing.T) {
	base, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	engine := &shutdownAdmissionEngine{ScriptedEngine: base, called: make(chan struct{})}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	setCreatedForTest(w)
	picked, resume := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var sink *WorkerTurnEventSink
	loop, releaseLoop := w.acquireSessionLoop()
	defer releaseLoop()
	runner := &TurnRunner{Worker: w, loop: loop, Work: w.Work,
		BeforeExecute: func(Lane, []QueuedItem) error {
			close(picked)
			select {
			case <-resume:
			case <-ctx.Done():
			}
			return nil
		},
		Execute: func(ctx context.Context, lane Lane, batch []QueuedItem) TurnSettle {
			return w.executeTurn(ctx, lane, batch, &sink)
		},
		AfterExecute: func(_ Lane, _ []QueuedItem, settle TurnSettle, more bool) error {
			w.signalStateChanged()
			if sink != nil {
				sink.CloseRunBoundary(settle, more)
			}
			return nil
		},
	}
	runnerDone := make(chan struct{})
	go func() { defer close(runnerDone); _ = runner.Run(ctx) }()
	defer func() { cancel(); <-runnerDone }()
	if response := w.HandlePrompt(json.RawMessage(`{"message":"pending"}`), false); !response.Success {
		t.Fatal(response.Error)
	}
	select {
	case <-picked:
	case <-ctx.Done():
		t.Fatal("turn not picked up")
	}
	changed := w.coreSnapshot().stateChanged
	done := make(chan DaemonResponse, 1)
	go func() { done <- w.HandleShutdown(ctx, nil) }()
	select {
	case <-changed:
	case <-ctx.Done():
		t.Fatal("shutdown did not close admission")
	}
	close(resume)
	select {
	case response := <-done:
		if !response.Success {
			t.Fatalf("shutdown: %+v", response)
		}
	case <-ctx.Done():
		t.Fatal("shutdown did not settle")
	}
	select {
	case <-engine.called:
		t.Fatal("engine ran after shutdown")
	default:
	}
	snapshot := w.Snapshot()
	if len(snapshot.steeringItems()) != 1 || snapshot.steeringItems()[0].Message != "pending" {
		t.Fatalf("picked-up prompt not restored: %+v", snapshot.steeringItems())
	}
}
