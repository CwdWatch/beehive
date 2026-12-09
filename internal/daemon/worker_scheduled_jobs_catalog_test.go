package daemon

import (
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestWorkerCronStoreNotifiesOnlyHeartbeatCatalogChanges(t *testing.T) {
	now := uint64(1700000000000)
	store := &workerCronJobStore{AgentCronJobStore: core.NewAgentCronJobStore(t.TempDir() + "/jobs.json")}
	changes := 0
	store.SetHeartbeatChangeHandler(func() { changes++ })
	input := core.CreateAgentCronJobInput{ActiveSessionID: "live", SessionID: "session", SessionFile: "/work/session.jsonl", Cwd: "/work", Prompt: "continue", ScheduleText: "every 5m", Now: &now}
	if _, err := store.Create(input); err != nil {
		t.Fatal(err)
	}
	if changes != 0 {
		t.Fatalf("ordinary creation: got %d notifications", changes)
	}
	heartbeat, err := store.CreateHeartbeat(input)
	if err != nil {
		t.Fatal(err)
	}
	if changes != 1 {
		t.Fatalf("heartbeat creation: got %d notifications", changes)
	}
	dispatches, err := store.ClaimDue(now+300000, now+300000)
	if err != nil {
		t.Fatal(err)
	}
	if len(dispatches) != 2 {
		t.Fatalf("got %d claims, want 2", len(dispatches))
	}
	for _, dispatch := range dispatches {
		settled := now + 300001
		if _, err := store.RecordDispatchResult(dispatch.ID, core.DispatchResultOptions{Now: &settled, Outcome: "ran"}); err != nil {
			t.Fatal(err)
		}
	}
	// The heartbeat's claim and its run result change what the heartbeat list shows.
	if changes != 3 {
		t.Fatalf("dispatch metadata: got %d notifications, want 3", changes)
	}
	if _, err := store.ManageHeartbeat("live", heartbeat.ID, core.HeartbeatManagementPause, now+300002); err != nil {
		t.Fatal(err)
	}
	if changes != 4 {
		t.Fatalf("heartbeat pause: got %d notifications, want 4", changes)
	}
}
