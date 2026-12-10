package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

type fallbackTestQueue struct {
	calls []core.AgentCronJob
	err   error
}

func (*fallbackTestQueue) Activity() core.HeartbeatSessionActivity {
	return core.HeartbeatSessionActivity{}
}
func (*fallbackTestQueue) PersistedTargetGone(core.AgentCronJob) bool { return false }
func (q *fallbackTestQueue) QueueScheduledFire(_ context.Context, job core.AgentCronJob, _ string) (ScheduledJobOutcome, error) {
	q.calls = append(q.calls, job)
	return ScheduledJobSkipped, q.err
}
func (*fallbackTestQueue) BeginDispatch(core.AgentCronDispatch) func() { return func() {} }
func (*fallbackTestQueue) RemoveQueuedHeartbeat(core.AgentCronJob, HeartbeatInboxRoute) error {
	return nil
}
func (*fallbackTestQueue) OnScheduledJobError(core.AgentCronJob, error) {}
func (*fallbackTestQueue) NowMillis() uint64                            { return 0 }

type fallbackTestRoute struct {
	calls []core.AgentCronJob
	admit bool
	err   error
}

func (r *fallbackTestRoute) RouteHeartbeatFire(job core.AgentCronJob, _ string) (bool, error) {
	r.calls = append(r.calls, job)
	return r.admit, r.err
}
func (*fallbackTestRoute) WithdrawHeartbeat(string) (bool, error) { return false, nil }

func TestHeartbeatInboxRetrySameDispatchIsNoop(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	inbox := core.NewMemorySessionInbox()
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active", AgentDir: dir}, engine)
	setCreatedForTest(worker)
	mailbox, err := core.OpenMailbox(filepath.Join(dir, "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	worker.mailbox = mailbox
	source := "heartbeat"
	job := core.AgentCronJob{ID: "heartbeat", Source: &source, Status: core.JobStatusActive, Prompt: "check"}
	hooks := NewQueueHooks(worker)
	hooks.SetHeartbeatInboxRoute(worker)
	for i := 0; i < 2; i++ {
		if _, err := hooks.QueueScheduledFire(context.Background(), job, "dispatch"); err != nil {
			t.Fatal(err)
		}
	}
	if count, _, _ := inbox.Count(); count != 1 || len(mailbox.Pending()) != 1 {
		t.Fatalf("retry duplicated heartbeat: inbox=%d pending=%+v", count, mailbox.Pending())
	}
}

func TestHeartbeatInboxAdmissionErrorDoesNotFallback(t *testing.T) {
	source := "heartbeat"
	job := core.AgentCronJob{ID: "heartbeat", Source: &source}
	failure := errors.New("mailbox failure")
	route := &fallbackTestRoute{err: failure}
	queue := &fallbackTestQueue{}
	hooks := NewQueueHooks(queue)
	hooks.SetHeartbeatInboxRoute(route)
	_, err := hooks.QueueScheduledFire(context.Background(), job, "")
	if !errors.Is(err, failure) || len(queue.calls) != 0 {
		t.Fatalf("error=%v direct queue=%v", err, queue.calls)
	}
}

func TestHeartbeatInboxWorkerFallback(t *testing.T) {
	for _, tc := range []struct {
		name     string
		disabled bool
		closed   bool
		inactive bool
		fallback bool
	}{
		{name: "enabled control"},
		{name: "settings disabled", disabled: true, fallback: true},
		{name: "closed session", closed: true, fallback: true},
		{name: "inactive job", inactive: true, fallback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.disabled {
				if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"agentInbox":{"enabled":false}}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
			if err != nil {
				t.Fatal(err)
			}
			inbox := core.NewMemorySessionInbox()
			engine.SetInbox(inbox)
			worker := NewWorker(WorkerConfig{ActiveSessionID: "active", AgentDir: dir}, engine)
			setCreatedForTest(worker)
			if tc.closed {
				engine.MarkSessionClosed()
			}
			source := "heartbeat"
			job := core.AgentCronJob{ID: "heartbeat", Source: &source, Status: core.JobStatusActive, Prompt: "prompt"}
			if tc.inactive {
				job.Status = core.JobStatusPaused
			}
			sentinel := errors.New("direct queue result")
			queue := &fallbackTestQueue{err: sentinel}
			hooks := NewQueueHooks(queue)
			hooks.SetHeartbeatInboxRoute(worker)
			outcome, err := hooks.QueueScheduledFire(context.Background(), job, "")
			messages := inbox.WaitingMessages()
			if tc.fallback {
				if len(queue.calls) != 1 || queue.calls[0].ID != job.ID || outcome != ScheduledJobSkipped || !errors.Is(err, sentinel) || len(messages) != 0 {
					t.Fatalf("direct=%v outcome=%v error=%v inbox=%v", queue.calls, outcome, err, messages)
				}
			} else if len(queue.calls) != 0 || outcome != ScheduledJobRan || err != nil || len(messages) != 1 {
				t.Fatalf("direct=%v outcome=%v error=%v inbox=%v", queue.calls, outcome, err, messages)
			}
		})
	}
}

func TestHeartbeatInboxFallbackAndPlainJobBypass(t *testing.T) {
	source := "heartbeat"
	heartbeat := core.AgentCronJob{ID: "heartbeat", Source: &source}
	plain := core.AgentCronJob{ID: "plain"}
	sentinel := errors.New("direct queue result")
	for _, tc := range []struct {
		name           string
		job            core.AgentCronJob
		route          *fallbackTestRoute
		wantRouteCalls int
		wantDirect     bool
	}{
		{"unavailable inbox", heartbeat, nil, 0, true},
		{"disabled inbox", heartbeat, &fallbackTestRoute{}, 1, true},
		{"admitted heartbeat", heartbeat, &fallbackTestRoute{admit: true}, 1, false},
		{"plain job bypasses inbox", plain, &fallbackTestRoute{admit: true}, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queue := &fallbackTestQueue{err: sentinel}
			hooks := NewQueueHooks(queue)
			if tc.route != nil {
				hooks.SetHeartbeatInboxRoute(tc.route)
			}
			outcome, err := hooks.QueueScheduledFire(context.Background(), tc.job, "")
			routeCalls := 0
			if tc.route != nil {
				routeCalls = len(tc.route.calls)
			}
			if routeCalls != tc.wantRouteCalls {
				t.Fatalf("route calls = %d, want %d", routeCalls, tc.wantRouteCalls)
			}
			if tc.wantDirect {
				if len(queue.calls) != 1 || queue.calls[0].ID != tc.job.ID || outcome != ScheduledJobSkipped || !errors.Is(err, sentinel) {
					t.Fatalf("direct calls = %v, outcome = %v, error = %v", queue.calls, outcome, err)
				}
			} else if len(queue.calls) != 0 || outcome != ScheduledJobRan || err != nil {
				t.Fatalf("direct calls = %v, outcome = %v, error = %v", queue.calls, outcome, err)
			}
		})
	}
}
