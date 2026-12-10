package core

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestGoalCompleteDoesNotMutateWhenWithdrawalFails(t *testing.T) {
	manager := NewSessionManager(t.TempDir())
	driver := NewGoalDriver()
	if _, err := driver.Start(manager, "finish the task", nil); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("withdrawal failed")
	runtime := &SessionRuntime{goalDriver: driver}
	runtime.SetGoalCompletePurge(func() error { return failure })
	var handlers HostRequestHandlers
	runtime.RegisterHostHandlers(manager, &handlers)
	handler, ok := handlers.Get("goal.complete")
	if !ok {
		t.Fatal("missing goal completion handler")
	}
	if _, err := handler(HostRequestPayload{Data: json.RawMessage(`{}`)}); !errors.Is(err, failure) {
		t.Fatalf("unexpected error: %v", err)
	}
	if state := driver.State(); state.Status != types.GoalStatusActive {
		t.Fatalf("goal changed after failed withdrawal: %+v", state)
	}
}

func TestRlmHeartbeatPauseDoesNotMutateWhenWithdrawalFails(t *testing.T) {
	store := NewAgentCronJobStore(t.TempDir() + "/jobs.json")
	source := "rlm_heartbeat"
	job, err := store.CreateRlmHeartbeat(CreateAgentCronJobInput{ActiveSessionID: "live", SessionID: "s", SessionFile: "/s", Cwd: "/", Source: &source, Prompt: "check", ScheduleText: "every 5m"})
	if err != nil {
		t.Fatal(err)
	}
	runtime := &SessionRuntime{cronStore: store, activeSessionID: "live"}
	failure := errors.New("withdrawal failed")
	runtime.SetCronMutationHook(func(m RlmHeartbeatMutation) error {
		if m.DropQueued {
			return failure
		}
		return nil
	})
	var handlers HostRequestHandlers
	runtime.RegisterHostHandlers(nil, &handlers)
	handler, ok := handlers.Get("rlm_heartbeat.update")
	if !ok {
		t.Fatal("missing heartbeat handler")
	}
	data, _ := json.Marshal(map[string]any{"type": "rlm_heartbeat.update", "id": job.ID, "status": "pause"})
	if _, err := handler(HostRequestPayload{Data: data}); !errors.Is(err, failure) {
		t.Fatalf("unexpected error: %v", err)
	}
	jobs, err := store.ListRlmHeartbeats("live", true)
	if err != nil || len(jobs) != 1 || jobs[0].Status != JobStatusActive {
		t.Fatalf("job changed after failed withdrawal: %+v, %v", jobs, err)
	}
}

func TestSessionRuntimeRegistersHandlersForAvailableStores(t *testing.T) {
	var handlers HostRequestHandlers
	runtime := &SessionRuntime{goalDriver: &GoalDriver{}}
	runtime.RegisterHostHandlers(nil, &handlers)
	if handlers.Len() != 3 {
		t.Fatalf("handlers without cron store = %d, want goal handlers only", handlers.Len())
	}
	if _, ok := handlers.Get("goal.get"); !ok {
		t.Fatal("goal handlers were not registered")
	}
	if _, ok := handlers.Get("rlm_heartbeat.list"); ok {
		t.Fatal("heartbeat handler registered without a cron store")
	}

	handlers = HostRequestHandlers{}
	runtime.cronStore = &AgentCronJobStore{}
	runtime.RegisterHostHandlers(nil, &handlers)
	if handlers.Len() != 7 {
		t.Fatalf("handlers with cron store = %d, want goal and heartbeat handlers", handlers.Len())
	}
	if _, ok := handlers.Get("rlm_heartbeat.list"); !ok {
		t.Fatal("heartbeat handler was not registered with a cron store")
	}
}
