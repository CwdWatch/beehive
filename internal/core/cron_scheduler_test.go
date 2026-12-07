package core

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

type cronSchedulerTestHooks struct {
	now      uint64
	runs     atomic.Int32
	finished atomic.Int32
}

func (h *cronSchedulerTestHooks) RunJob(context.Context, *AgentCronJob) (*string, error) {
	h.runs.Add(1)
	return nil, nil
}
func (h *cronSchedulerTestHooks) Now() uint64 { return h.now }
func (h *cronSchedulerTestHooks) BeginDispatch(*AgentCronDispatch) func() {
	return func() { h.finished.Add(1) }
}

type cronSchedulerErrorHooks struct{ now uint64 }

func (h *cronSchedulerErrorHooks) Now() uint64 { return h.now }
func (h *cronSchedulerErrorHooks) RunJob(context.Context, *AgentCronJob) (*string, error) {
	skipped := "skipped"
	return &skipped, errors.New("delivery failed")
}

func TestCronSchedulerCountsFailureEvenWhenHookReturnsSkipped(t *testing.T) {
	const now uint64 = 1_700_000_000_000
	createdAt := now - 60_000
	store := NewAgentCronJobStore(filepath.Join(t.TempDir(), "jobs.json"))
	_, err := store.Create(CreateAgentCronJobInput{
		ActiveSessionID: "live-1", SessionID: "session-1", SessionFile: "/work/session.jsonl", Cwd: "/work",
		Prompt: "tick", ScheduleText: "in 1m", Now: &createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	scheduler := NewAgentCronScheduler(store, &cronSchedulerErrorHooks{now: now})
	ran, err := scheduler.RunDue(context.Background())
	if err != nil || ran != 1 {
		t.Fatalf("RunDue = %d, %v; want 1, nil", ran, err)
	}
}

func TestFailureBackoffMsCapsExponentialDelay(t *testing.T) {
	for _, test := range []struct {
		failures uint32
		want     uint64
	}{{0, 120_000}, {1, 120_000}, {2, 240_000}, {3, 480_000}, {5, 1_920_000}, {6, 3_600_000}, {60, 3_600_000}} {
		if got := FailureBackoffMs(test.failures); got != test.want {
			t.Errorf("FailureBackoffMs(%d) = %d, want %d", test.failures, got, test.want)
		}
	}
}

func TestAgentCronSchedulerRunsClaimedJobAndEndsDispatch(t *testing.T) {
	const now uint64 = 1_700_000_000_000
	createdAt := now - 60_000
	store := NewAgentCronJobStore(filepath.Join(t.TempDir(), "jobs.json"))
	job, err := store.Create(CreateAgentCronJobInput{
		ActiveSessionID: "live-1", SessionID: "session-1", SessionFile: "/work/session.jsonl", Cwd: "/work",
		Prompt: "tick", ScheduleText: "in 1m", Now: &createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	hooks := &cronSchedulerTestHooks{now: now}
	scheduler := NewAgentCronScheduler(store, hooks)
	ran, err := scheduler.RunDue(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ran != 1 || hooks.runs.Load() != 1 || hooks.finished.Load() != 1 {
		t.Fatalf("dispatch result: ran=%d executions=%d finished=%d", ran, hooks.runs.Load(), hooks.finished.Load())
	}
	jobs, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].ID != job.ID || jobs[0].Status != JobStatusCompleted || jobs[0].RunCount != 1 {
		t.Fatalf("unexpected recorded job state: %+v", jobs)
	}
}

type blockingCronHooks struct {
	now     uint64
	started chan struct{}
	release chan struct{}
}

func (h *blockingCronHooks) Now() uint64 { return h.now }
func (h *blockingCronHooks) RunJob(context.Context, *AgentCronJob) (*string, error) {
	close(h.started)
	<-h.release
	return nil, nil
}

func TestCronSchedulerStopDoesNotWaitForBlockedJob(t *testing.T) {
	const now uint64 = 1_700_000_000_000
	createdAt := now - 60_000
	store := NewAgentCronJobStore(filepath.Join(t.TempDir(), "jobs.json"))
	_, err := store.Create(CreateAgentCronJobInput{
		ActiveSessionID: "live-1", SessionID: "session-1", SessionFile: "/work/session.jsonl", Cwd: "/work",
		Prompt: "tick", ScheduleText: "in 1m", Now: &createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	hooks := &blockingCronHooks{now: now, started: make(chan struct{}), release: make(chan struct{})}
	scheduler := NewAgentCronScheduler(store, hooks)
	scheduler.Start()
	done := scheduler.timerDone
	defer func() { scheduler.Stop(); close(hooks.release); <-done }()
	select {
	case <-hooks.started:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not start")
	}
	stopped := make(chan struct{})
	go func() { scheduler.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("Stop waited for blocked job")
	}
}

type orderedBacklogHooks struct {
	now          uint64
	claimed, ran []string
}

func (h *orderedBacklogHooks) Now() uint64 { return h.now }
func (h *orderedBacklogHooks) BeginDispatch(d *AgentCronDispatch) func() {
	h.claimed = append(h.claimed, d.Job.ID)
	return nil
}
func (h *orderedBacklogHooks) RunJob(_ context.Context, job *AgentCronJob) (*string, error) {
	h.ran = append(h.ran, job.ID)
	return nil, nil
}

func TestCronRecoveredRecurringBacklogKeepsSessionClaimOrder(t *testing.T) {
	old := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(old)
	const now uint64 = 1_700_000_000_000
	createdAt := now - 180_000
	store := NewAgentCronJobStore(filepath.Join(t.TempDir(), "jobs.json"))
	for i := 0; i < 8; i++ {
		_, err := store.Create(CreateAgentCronJobInput{ActiveSessionID: "live", SessionID: "session", SessionFile: "/work/session.jsonl", Cwd: "/work", Prompt: fmt.Sprint(i), ScheduleText: "every 1m", Now: &createdAt})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.ClaimDue(now-60_000, now-60_000); err != nil {
		t.Fatal(err)
	}
	hooks := &orderedBacklogHooks{now: now}
	ran, err := NewAgentCronScheduler(store, hooks).RunDue(context.Background())
	if err != nil || ran != 8 {
		t.Fatalf("RunDue = %d, %v", ran, err)
	}
	if !reflect.DeepEqual(hooks.ran, hooks.claimed) {
		t.Fatalf("run order %v differs from claim order %v", hooks.ran, hooks.claimed)
	}
}
