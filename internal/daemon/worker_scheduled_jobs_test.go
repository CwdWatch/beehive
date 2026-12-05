package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"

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
