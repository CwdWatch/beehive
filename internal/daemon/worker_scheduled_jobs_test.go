package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestScheduledFireAndWithdrawalUseSessionLoopWithoutCoreLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	store := writeWorkerSavedSession(t, path, "test")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString(`{"type":"session_state","id":"state1","timestamp":"2026-01-01T00:00:00Z","state":{"status":"active"}}` + "\n"); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{}, nil)
	w.lockCore()
	w.Core.Store, w.Core.Created = store, true
	w.unlockCore()
	ctx, stop := context.WithCancel(context.Background())
	loop := newSessionLoop(ctx, w.Core)
	w.sessionLoop, w.sessionRefs = loop, 1
	defer func() { stop(); <-loop.stopped }()
	job := core.AgentCronJob{ID: "job", Status: core.JobStatusActive, SessionID: store.Header.ID, SessionFile: path, Prompt: "prompt"}
	result := make(chan error, 1)
	fireCtx, cancelFire := context.WithCancel(context.Background())
	defer cancelFire()
	w.Mu.Lock()
	go func() { _, err := w.QueueScheduledFire(fireCtx, job, "dispatch"); result <- err }()
	select {
	case <-w.Work:
	case <-time.After(2 * time.Second):
		w.Mu.Unlock()
		t.Fatal("admission waited for core lock")
	}
	cancelFire()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			w.Mu.Unlock()
			t.Fatalf("fire error = %v", err)
		}
	case <-time.After(2 * time.Second):
		w.Mu.Unlock()
		t.Fatal("withdrawal waited for core lock")
	}
	w.Mu.Unlock()
}

func TestScheduledFirePayload(t *testing.T) {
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
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	for _, heartbeat := range []bool{false, true} {
		name := "plain"
		if heartbeat {
			name = "heartbeat"
		}
		t.Run(name, func(t *testing.T) {
			w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
			w.Core.Store = store
			setCreatedForTest(w)
			job := core.AgentCronJob{ID: "job", Status: core.JobStatusActive, SessionID: store.Header.ID, SessionFile: path, Prompt: "check now", RunCount: 3, Schedule: core.AgentCronSchedule{Expression: "0 5 * * *"}}
			if heartbeat {
				source := "heartbeat"
				job.Source = &source
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			result := make(chan error, 1)
			go func() {
				_, err := w.QueueScheduledFire(ctx, job, "")
				result <- err
			}()
			select {
			case <-w.Work:
			case err := <-result:
				t.Fatalf("fire returned before enqueue: %v", err)
			case <-ctx.Done():
				t.Fatal("fire did not enqueue")
			}
			w.lockCore()
			queue := w.Core.followUpItems()
			if heartbeat {
				queue = w.Core.steeringItems()
			}
			if len(queue) != 1 {
				w.unlockCore()
				t.Fatalf("queue length = %d, want 1", len(queue))
			}
			item := queue[0]
			w.unlockCore()
			if heartbeat {
				var row core.CustomMessage
				if err := json.Unmarshal(item.CustomMessage, &row); err != nil {
					t.Fatal(err)
				}
				want := "[heartbeat: 0 5 * * * run#3]\n\ncheck now"
				if row.CustomType != core.HEARTBEAT_PROMPT_CUSTOM_TYPE || row.Content.Text != want || item.Message != want || item.Preview == nil || *item.Preview != "Heartbeat prompt: "+want || item.QueueKey == nil || *item.QueueKey != "heartbeat:job" {
					t.Errorf("heartbeat row = %#v, queued item = %#v", row, item)
				}
			} else if item.Message != job.Prompt || item.Preview != nil || len(item.CustomMessage) != 0 || item.QueueKey != nil {
				t.Errorf("plain queued item = %#v", item)
			}
			if item.AdmissionID == nil || *item.AdmissionID == "" || *item.AdmissionID == job.ID {
				t.Errorf("admission ID = %v", item.AdmissionID)
			}
			item.Done <- TurnSettle{Kind: TurnCompleted}
			select {
			case err := <-result:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("fire did not settle")
			}
		})
	}
	t.Run("inactive", func(t *testing.T) {
		w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
		w.Core.Store = store
		setCreatedForTest(w)
		job := core.AgentCronJob{ID: "job", Status: core.JobStatusCancelled, SessionID: store.Header.ID, SessionFile: path, Prompt: "check now"}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		outcome, err := w.QueueScheduledFire(ctx, job, "")
		if err != nil || outcome != ScheduledJobSkipped || len(w.Core.followUpItems()) != 0 || len(w.Core.steeringItems()) != 0 {
			t.Fatalf("inactive fire: outcome=%v err=%v steering=%d follow-up=%d", outcome, err, len(w.Core.steeringItems()), len(w.Core.followUpItems()))
		}
	})
}

func TestScheduledWorkerReadsPublishedStateWithoutCoreLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions", "session.jsonl")
	store := writeWorkerSavedSession(t, path, "test")
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.lockCore()
	w.Core.Store = store
	w.Core.Created = true
	w.Core.CWD = "/work"
	w.Core.RuntimeKind = "daemon"
	w.Core.Busy = true
	w.Core.RetryAbortRequested = true
	w.Core.PendingNextTurn = []parkedTurnRow{{Row: json.RawMessage(`{}`)}}
	w.Core.setQueue(LaneFollowUp, []QueuedItem{{Message: "work"}})
	w.unlockCore()
	type state struct {
		binding        SessionJobBinding
		activity       core.HeartbeatSessionActivity
		runtime        string
		savedProtected bool
		workflowDir    string
	}
	done := make(chan state, 1)
	w.Mu.Lock()
	go func() {
		binding, activity, runtime := w.sessionJobBinding(), w.Activity(), w.runtimeKind()
		payload, _ := json.Marshal(map[string]string{"sessionPath": path})
		protected := !w.HandleDeleteSavedSession(payload).Success
		memory, err := w.workflowMemoryTarget(core.WorkflowHarnessMemory{ScopeInputField: "scope"}, map[string]any{"scope": "local"})
		dir := ""
		if err == nil && memory != nil {
			dir = memory.dir
		}
		done <- state{binding, activity, runtime, protected, dir}
	}()
	var got state
	var ready bool
	select {
	case got = <-done:
		ready = true
	case <-time.After(2 * time.Second):
	}
	w.Mu.Unlock()
	if !ready {
		got = <-done
		t.Fatal("scheduled state readers waited for core lock")
	}
	dir := core.LocalHarnessDirForLog(path)
	want := state{SessionJobBinding{ActiveSessionID: "active", SessionID: store.Header.ID, SessionFile: path, Cwd: "/work"}, core.HeartbeatSessionActivity{IsStreaming: true, IsRetrying: true, HasPendingSessionWork: true, UnfinishedActionCount: 1}, "daemon", true, *dir}
	if got != want {
		t.Fatalf("scheduled state = %+v; want %+v", got, want)
	}
}

func TestScheduledWorkerActivityIncludesPausedQueue(t *testing.T) {
	w := NewWorker(WorkerConfig{}, nil)
	w.lockCore()
	w.Core.QueuedInputSuspended = true
	w.Core.setQueue(LaneFollowUp, []QueuedItem{{Message: "user"}})
	w.unlockCore()
	source := "heartbeat"
	if !core.ShouldDeferHeartbeatCronJob(core.AgentCronJob{Source: &source}, w.Activity()) {
		t.Fatal("heartbeat must defer for a paused user queue")
	}
	w.lockCore()
	w.Core.setQueue(LaneFollowUp, nil)
	w.Core.RunningToolCalls["tool"] = struct{}{}
	w.unlockCore()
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
	w.Core.Store = store
	setCreatedForTest(w)
	job := core.AgentCronJob{ID: "job", Status: core.JobStatusActive, SessionID: store.Header.ID, SessionFile: path, Prompt: "prompt"}
	for _, tc := range []struct {
		settle TurnSettle
		want   ScheduledJobOutcome
	}{
		{TurnSettle{Kind: TurnAborted}, ScheduledJobRan},
		{TurnSettle{Kind: TurnWithdrawn, Text: "removed"}, ScheduledJobSkipped},
	} {
		result := make(chan ScheduledJobOutcome, 1)
		go func() {
			outcome, err := w.QueueScheduledFire(context.Background(), job, "")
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
		w.lockCore()
		item := w.Core.followUpItems()[0]
		w.Core.setQueue(LaneFollowUp, nil)
		w.unlockCore()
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

func TestScheduledFireDeadlineRecordsAdmissionAndCoalescesHeartbeat(t *testing.T) {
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
	w.Core.Store = store
	setCreatedForTest(w)
	source := "heartbeat"
	job := core.AgentCronJob{ID: "job", Status: core.JobStatusActive, SessionID: store.Header.ID, SessionFile: path, Source: &source, Prompt: "prompt"}
	for i := 0; i < 2; i++ {
		ctx := scheduledDeadlineContext{done: make(chan struct{})}
		result := make(chan ScheduledJobOutcome, 1)
		go func() {
			outcome, err := w.QueueScheduledFire(ctx, job, "")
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
		if got := <-result; got != ScheduledJobRan {
			t.Fatalf("deadline outcome %v, want admitted", got)
		}
		w.lockCore()
		count := len(w.Core.steeringItems())
		w.unlockCore()
		if count != 1 {
			t.Fatalf("after fire %d queue has %d entries, want 1", i, count)
		}
	}
	ctx := scheduledDeadlineContext{done: make(chan struct{})}
	result := make(chan ScheduledJobOutcome, 1)
	go func() {
		outcome, _ := w.QueueScheduledFire(ctx, job, "")
		result <- outcome
	}()
	<-w.Work
	w.lockCore()
	admissionID := *w.Core.steeringItems()[0].AdmissionID
	w.Core.setQueue(LaneSteering, nil)
	w.Core.RunningAdmissionIDs[admissionID] = struct{}{}
	cancelled := false
	w.turnCancel = func() { cancelled = true }
	w.unlockCore()
	close(ctx.done)
	if got := <-result; got != ScheduledJobRan || cancelled {
		t.Fatalf("running deadline: outcome %v, cancelled %v", got, cancelled)
	}
}
