package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func scheduledTestSession(t *testing.T, path string) *SessionFile {
	t.Helper()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	id := core.SessionIDFromRef(path)
	header, err := json.Marshal(map[string]any{"type": "session", "id": id, "timestamp": "2026-01-01T00:00:00Z", "cwd": t.TempDir(), "sessionName": "test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Create(context.Background(), id, string(header)); err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Append(context.Background(), id, `{"type":"session_state","id":"state1","timestamp":"2026-01-01T00:00:00Z","state":{"status":"active"}}`); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestScheduledFireAndWithdrawalUseSessionLoop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	store := scheduledTestSession(t, path)
	path = store.Path
	w := NewWorker(WorkerConfig{}, nil)
	w.mutateCoreForTest(t, func(session *SessionCore) {
		session.Store, session.Created = store, true
	})
	job := core.AgentCronJob{ID: "job", Status: core.JobStatusActive, SessionID: store.Header.ID, SessionFile: path, Prompt: "prompt"}
	result := make(chan error, 1)
	fireCtx, cancelFire := context.WithCancel(context.Background())
	defer cancelFire()
	release := w.holdSessionLoopForTest(t)
	go func() { _, err := w.QueueScheduledFire(fireCtx, job, "dispatch"); result <- err }()
	select {
	case <-w.Work:
		t.Fatal("admission bypassed busy session loop")
	case <-time.After(200 * time.Millisecond):
	}
	release()
	select {
	case <-w.Work:
	case <-time.After(2 * time.Second):
		t.Fatal("admission did not complete")
	}
	cancelFire()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("fire error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("withdrawal did not complete")
	}
}

func TestScheduledFirePayload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions", "session.jsonl")
	store := scheduledTestSession(t, path)
	path = store.Path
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
			var queue []QueuedItem
			w.mutateCoreForTest(t, func(session *SessionCore) {
				queue = session.followUpItems()
				if heartbeat {
					queue = session.steeringItems()
				}
			})
			if len(queue) != 1 {
				t.Fatalf("queue length = %d, want 1", len(queue))
			}
			item := queue[0]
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

func TestScheduledWorkerReadsPublishedStateWhileSessionLoopBusy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions", "session.jsonl")
	store := scheduledTestSession(t, path)
	path = store.Path
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.mutateCoreForTest(t, func(session *SessionCore) {
		session.Store = store
		session.Created = true
		session.CWD = "/work"
		session.RuntimeKind = "daemon"
		session.Busy = true
		session.RetryAbortRequested = true
		session.PendingNextTurn = []parkedTurnRow{{Row: json.RawMessage(`{}`)}}
		session.setQueue(LaneFollowUp, []QueuedItem{{Message: "work"}})
	})
	type state struct {
		binding        SessionJobBinding
		activity       core.HeartbeatSessionActivity
		runtime        string
		savedProtected bool
		workflowDir    string
	}
	done := make(chan state, 1)
	release := w.holdSessionLoopForTest(t)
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
	release()
	if !ready {
		got = <-done
		t.Fatal("scheduled state readers waited for busy session loop")
	}
	dir := core.LocalHarnessDirForLog(path)
	if dir == nil {
		t.Fatal("saved session has no harness directory")
	}
	want := state{SessionJobBinding{ActiveSessionID: "active", SessionID: store.Header.ID, SessionFile: path, Cwd: "/work"}, core.HeartbeatSessionActivity{IsStreaming: true, IsRetrying: true, HasPendingSessionWork: true, UnfinishedActionCount: 1}, "daemon", true, *dir}
	if got != want {
		t.Fatalf("scheduled state = %+v; want %+v", got, want)
	}
}

func TestScheduledWorkerActivityIncludesPausedQueue(t *testing.T) {
	w := NewWorker(WorkerConfig{}, nil)
	w.mutateCoreForTest(t, func(session *SessionCore) {
		session.QueuedInputSuspended = true
		session.setQueue(LaneFollowUp, []QueuedItem{{Message: "user"}})
	})
	source := "heartbeat"
	if !core.ShouldDeferHeartbeatCronJob(core.AgentCronJob{Source: &source}, w.Activity()) {
		t.Fatal("heartbeat must defer for a paused user queue")
	}
	w.mutateCoreForTest(t, func(session *SessionCore) {
		session.setQueue(LaneFollowUp, nil)
		session.RunningToolCalls["tool"] = struct{}{}
	})
	if core.ShouldDeferHeartbeatCronJob(core.AgentCronJob{Source: &source}, w.Activity()) {
		t.Fatal("a tool alone is not queued work")
	}
}

func TestScheduledWorkerFireSettleAndPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions", "session.jsonl")
	store := scheduledTestSession(t, path)
	path = store.Path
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
		var item QueuedItem
		w.mutateCoreForTest(t, func(session *SessionCore) {
			item = session.followUpItems()[0]
			session.setQueue(LaneFollowUp, nil)
		})
		if item.Policy != TurnInjected {
			t.Errorf("policy = %v, want injected", item.Policy)
		}
		item.Done <- tc.settle
		if got := <-result; got != tc.want {
			t.Errorf("settle %v: got %v want %v", tc.settle.Kind, got, tc.want)
		}
	}
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Delete(context.Background(), core.SessionIDFromRef(path)); err != nil {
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
	store := scheduledTestSession(t, path)
	path = store.Path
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
		var count int
		w.mutateCoreForTest(t, func(session *SessionCore) { count = len(session.steeringItems()) })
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
	cancelled := false
	w.mutateCoreForTest(t, func(session *SessionCore) {
		admissionID := *session.steeringItems()[0].AdmissionID
		session.setQueue(LaneSteering, nil)
		session.RunningAdmissionIDs[admissionID] = struct{}{}
		w.turnCancel = func() { cancelled = true }
	})
	close(ctx.done)
	if got := <-result; got != ScheduledJobRan || cancelled {
		t.Fatalf("running deadline: outcome %v, cancelled %v", got, cancelled)
	}
}

func TestScheduledGoalWakeUsesContinuationGates(t *testing.T) {
	store := scheduledTestSession(t, filepath.Join(t.TempDir(), "goal.jsonl"))
	engine := &AgentSessionEngine{goalContinuation: &GoalContinuationGate{}}
	session := &core.SessionEngine{Session: &core.AgentSession{Session: core.InMemory(t.TempDir())}, GoalDriver: core.NewGoalDriver()}
	if seeded, err := session.SeedInitialGoal("work", nil); err != nil || !seeded {
		t.Fatalf("seed: %v, %v", seeded, err)
	}
	engine.AdoptHandles(session)
	w := NewWorker(WorkerConfig{}, engine)
	w.mutateCoreForTest(t, func(s *SessionCore) { s.Store, s.Created = store, true })
	jobs, delivered := 1, 0
	engine.LiveHandles().BackgroundBashProbe = func() int { return jobs }
	engine.SetWorkerCallbacks(EngineCallbacks{GoalAdmission: func(any) error { delivered++; return nil }})
	source := "goal_backoff_wake"
	job := core.AgentCronJob{ID: "wake", Source: &source, Status: core.JobStatusActive, SessionID: store.Header.ID, SessionFile: store.Path, Prompt: core.GoalBackoffWakeMarkerText}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := w.QueueScheduledFire(ctx, job, "dispatch")
	if err != nil || delivered != 0 || w.coreSnapshot().FollowUpCount != 0 || session.GoalState().ContinuationsUsed != 0 {
		t.Fatalf("wake bypassed running job: %v, delivered=%d queued=%d", err, delivered, w.coreSnapshot().FollowUpCount)
	}
	jobs = 0
	engine.RetryGoalContinuation()
	engine.RetryGoalContinuation()
	if delivered != 1 || session.GoalState().ContinuationsUsed != 1 {
		t.Fatalf("expected one continuation on completion, got %d", delivered)
	}
}
