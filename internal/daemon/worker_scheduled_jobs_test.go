package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestScheduledWorkerActivityIncludesPausedQueue(t *testing.T) {
	w := NewWorker(WorkerConfig{}, nil)
	w.Core.QueuedInputSuspended = true
	w.Core.FollowUp = []QueuedItem{{Message: "user"}}
	source := "heartbeat"
	if !core.ShouldDeferHeartbeatCronJob(core.AgentCronJob{Source: &source}, w.Activity()) {
		t.Fatal("heartbeat must defer for a paused user queue")
	}
	w.Core.FollowUp = nil
	w.Core.RunningToolCalls["tool"] = struct{}{}
	if core.ShouldDeferHeartbeatCronJob(core.AgentCronJob{Source: &source}, w.Activity()) {
		t.Fatal("a tool alone is not queued work")
	}
}

func TestScheduledWorkerFireSettleAndPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions", "session.jsonl")
	store := writeWorkerSavedSession(t, path, "test")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"type":"session_state","id":"state1","timestamp":"2026-01-01T00:00:00Z","state":{"status":"active"}}` + "\n")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.Created = true
	w.Core.Store = store
	job := core.AgentCronJob{ID: "job", SessionID: store.Header.ID, SessionFile: path, Prompt: "prompt"}
	for _, tc := range []struct {
		settle TurnSettle
		want   ScheduledJobOutcome
	}{
		{TurnSettle{Kind: TurnAborted}, ScheduledJobRan},
		{TurnSettle{Kind: TurnWithdrawn, Text: "removed"}, ScheduledJobSkipped},
	} {
		result := make(chan ScheduledJobOutcome, 1)
		go func() {
			outcome, err := w.QueueScheduledFire(context.Background(), job)
			if err != nil {
				t.Errorf("fire: %v", err)
			}
			result <- outcome
		}()
		select {
		case <-w.Work:
		case got := <-result:
			t.Fatalf("fire returned before enqueue: %v", got)
		}
		w.Mu.Lock()
		item := w.Core.FollowUp[0]
		w.Core.FollowUp = nil
		w.Mu.Unlock()
		if item.Policy != TurnInjected {
			t.Errorf("policy = %v, want injected", item.Policy)
		}
		item.Done <- tc.settle
		if got := <-result; got != tc.want {
			t.Errorf("settle %v: got %v want %v", tc.settle.Kind, got, tc.want)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if !w.PersistedTargetGone(job) {
		t.Fatal("deleted session remains a runnable target")
	}
}

type scheduledDeadlineContext struct{ done chan struct{} }

func (c scheduledDeadlineContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c scheduledDeadlineContext) Done() <-chan struct{}       { return c.done }
func (c scheduledDeadlineContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}
func (c scheduledDeadlineContext) Value(any) any { return nil }

func TestScheduledFireDeadlineLeavesQueueAndCoalescesHeartbeat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions", "session.jsonl")
	store := writeWorkerSavedSession(t, path, "test")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"type":"session_state","id":"state1","timestamp":"2026-01-01T00:00:00Z","state":{"status":"active"}}` + "\n")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.Created = true
	w.Core.Store = store
	source := "heartbeat"
	job := core.AgentCronJob{ID: "job", SessionID: store.Header.ID, SessionFile: path, Source: &source, Prompt: "prompt"}
	for i := 0; i < 2; i++ {
		ctx := scheduledDeadlineContext{done: make(chan struct{})}
		result := make(chan ScheduledJobOutcome, 1)
		go func() {
			outcome, err := w.QueueScheduledFire(ctx, job)
			if err != nil {
				t.Errorf("fire: %v", err)
			}
			result <- outcome
		}()
		select {
		case <-w.Work:
		case got := <-result:
			t.Fatalf("early return %v", got)
		}
		close(ctx.done)
		if got := <-result; got != ScheduledJobSkipped {
			t.Fatalf("deadline outcome %v", got)
		}
		w.Mu.Lock()
		count := len(w.Core.Steering)
		w.Mu.Unlock()
		if count != 1 {
			t.Fatalf("after fire %d queue has %d entries, want 1", i, count)
		}
	}
	ctx := scheduledDeadlineContext{done: make(chan struct{})}
	result := make(chan ScheduledJobOutcome, 1)
	go func() {
		outcome, _ := w.QueueScheduledFire(ctx, job)
		result <- outcome
	}()
	<-w.Work
	w.Mu.Lock()
	w.Core.Steering = nil
	w.Core.RunningAdmissionIDs[job.ID] = struct{}{}
	cancelled := false
	w.turnCancel = func() { cancelled = true }
	w.Mu.Unlock()
	close(ctx.done)
	if got := <-result; got != ScheduledJobSkipped || cancelled {
		t.Fatalf("running deadline: outcome %v, cancelled %v", got, cancelled)
	}
}
