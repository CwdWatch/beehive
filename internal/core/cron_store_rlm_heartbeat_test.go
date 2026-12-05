package core

import "testing"

func TestRlmHeartbeatManagement(t *testing.T) {
	const now uint64 = 1_700_000_000_000
	store := NewAgentCronJobStore(t.TempDir() + "/jobs.json")
	job, err := store.CreateRlmHeartbeat(CreateAgentCronJobInput{
		ActiveSessionID: "live-1", SessionID: "session-1", SessionFile: "/work/session.jsonl", Cwd: "/work",
		Prompt: "watch pods", ScheduleText: "every 10m", Now: ptrUint64(now),
	})
	if err != nil {
		t.Fatal(err)
	}
	listed, err := store.ListRlmHeartbeats("live-1", false)
	if err != nil || len(listed) != 1 || listed[0].ID != job.ID {
		t.Fatalf("list: jobs=%+v err=%v", listed, err)
	}
	pauseAt := now + 1
	paused, err := store.UpdateRlmHeartbeat("live-1", job.ID, RlmHeartbeatUpdate{Status: statusPtr(RlmHeartbeatPause), Now: &pauseAt})
	if err != nil || paused == nil || paused.Status != JobStatusPaused || paused.NextRunAt != nil {
		t.Fatalf("pause: job=%+v err=%v", paused, err)
	}
	label := " cluster "
	resumeAt := now + 2
	resumed, err := store.UpdateRlmHeartbeat("live-1", job.ID, RlmHeartbeatUpdate{Label: &label, Status: statusPtr(RlmHeartbeatResume), Now: &resumeAt})
	if err != nil || resumed == nil || resumed.Status != JobStatusActive || resumed.NextRunAt == nil || resumed.Label == nil || *resumed.Label != "cluster" {
		t.Fatalf("resume: job=%+v err=%v", resumed, err)
	}
	bad := "in 10m"
	if _, err = store.UpdateRlmHeartbeat("live-1", job.ID, RlmHeartbeatUpdate{ScheduleText: &bad, Now: &resumeAt}); err == nil {
		t.Fatal("one-shot schedule was accepted")
	}
	deleted, err := store.DeleteRlmHeartbeat("live-1", job.ID, now+3)
	if err != nil || deleted == nil || deleted.Status != JobStatusCancelled || deleted.NextRunAt != nil {
		t.Fatalf("delete: job=%+v err=%v", deleted, err)
	}
	inactive, err := store.ListRlmHeartbeats("live-1", true)
	if err != nil || len(inactive) != 1 || inactive[0].Status != JobStatusCancelled {
		t.Fatalf("include inactive: jobs=%+v err=%v", inactive, err)
	}
}

func statusPtr(status RlmHeartbeatStatusUpdate) *RlmHeartbeatStatusUpdate { return &status }
