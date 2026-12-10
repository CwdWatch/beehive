package daemon

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

type orderingStore struct {
	ScheduledJobStore
	dispatches []core.AgentCronDispatch
}

func (s *orderingStore) RecoverInterruptedDispatches(uint64) ([]core.AgentCronJob, error) {
	return nil, nil
}
func (s *orderingStore) ClaimDue(uint64, uint64) ([]core.AgentCronDispatch, error) {
	return s.dispatches, nil
}
func (s *orderingStore) GetClaimedJob(id string) (core.AgentCronJob, bool) {
	for _, d := range s.dispatches {
		if d.Job.ID == id {
			return d.Job, true
		}
	}
	return core.AgentCronJob{}, false
}
func (s *orderingStore) RecordDispatchResult(string, core.DispatchResultOptions) (*core.AgentCronJob, error) {
	return nil, nil
}

type orderingHooks struct {
	claims  []string
	started chan string
	release chan struct{}
}

func (h *orderingHooks) NowMillis() uint64                          { return 1 }
func (h *orderingHooks) PersistedTargetGone(core.AgentCronJob) bool { return false }
func (h *orderingHooks) HeartbeatActivity() core.HeartbeatSessionActivity {
	return core.HeartbeatSessionActivity{}
}
func (h *orderingHooks) BeginDispatch(d core.AgentCronDispatch) func() {
	if d.Job.ActiveSessionID == "a" {
		h.claims = append(h.claims, d.Job.ID)
	}
	return nil
}
func (h *orderingHooks) QueueScheduledFire(ctx context.Context, job core.AgentCronJob, _ string) (ScheduledJobOutcome, error) {
	h.started <- job.ID
	if job.ID == "a1" {
		select {
		case <-h.release:
		case <-ctx.Done():
			return ScheduledJobSkipped, ctx.Err()
		}
	}
	return ScheduledJobRan, nil
}
func (h *orderingHooks) RemoveQueuedHeartbeat(core.AgentCronJob) error { return nil }
func (h *orderingHooks) OnScheduledJobError(core.AgentCronJob, error)  {}
func (h *orderingHooks) SetHeartbeatInboxRoute(HeartbeatInboxRoute)    {}

func TestScheduledDispatchClaimOrderAndIndependentSessionProgress(t *testing.T) {
	store := &orderingStore{}
	for _, v := range []struct{ id, session string }{{"a1", "a"}, {"a2", "a"}, {"a3", "a"}, {"b1", "b"}} {
		store.dispatches = append(store.dispatches, core.AgentCronDispatch{ID: v.id, Job: core.AgentCronJob{ID: v.id, ActiveSessionID: v.session}})
	}
	hooks := &orderingHooks{started: make(chan string, 4), release: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan struct {
		count int
		err   error
	}, 1)
	go func() {
		count, err := NewAgentCronScheduler(store, hooks).RunDue(ctx, 1)
		done <- struct {
			count int
			err   error
		}{count, err}
	}()
	var a []string
	seenB, seenFirst := false, false
	for !seenB || !seenFirst {
		select {
		case id := <-hooks.started:
			if id == "b1" {
				seenB = true
			} else {
				a = append(a, id)
				if id == "a1" {
					seenFirst = true
				}
			}
		case <-ctx.Done():
			t.Fatal("first session and independent session did not both start")
		}
	}
	close(hooks.release)
	var result struct {
		count int
		err   error
	}
	select {
	case result = <-done:
	case <-ctx.Done():
		t.Fatal("dispatch pass did not finish")
	}
	for len(hooks.started) > 0 {
		id := <-hooks.started
		if id != "b1" {
			a = append(a, id)
		}
	}
	if result.err != nil || result.count != 4 {
		t.Fatalf("RunDue = %d, %v", result.count, result.err)
	}
	if !reflect.DeepEqual(a, hooks.claims) {
		t.Fatalf("same-session execution order %v differs from claim order %v", a, hooks.claims)
	}
}
