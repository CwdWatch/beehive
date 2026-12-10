package core

import "testing"

func TestRlmHeartbeatManagement(t *testing.T) {
	const now uint64 = 1_700_000_000_000
	store := NewAgentCronJobStore(t.TempDir() + "/jobs.json")
	job, err := store.CreateRlmHeartbeat(CreateAgentCronJobInput{
		ActiveSessionID: "live-1", SessionID: "session-1", SessionFile: "/work/session.jsonl", Cwd: "/work",
		Prompt: "watch pods", ScheduleText: "every 10m", Now: new(now),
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

func TestDeleteDuplicateRlmHeartbeatStopsEveryCopy(t *testing.T) {
	const now uint64 = 1_700_000_000_000
	path := t.TempDir() + "/jobs.json"
	store := NewAgentCronJobStore(path)
	job, err := store.CreateRlmHeartbeat(CreateAgentCronJobInput{
		ActiveSessionID: "live", SessionID: "session", SessionFile: "/work/session.jsonl", Cwd: "/work",
		Prompt: "check", ScheduleText: "every 10m", Now: new(now),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := writeCronTestState(store, "", CronJobsState{Jobs: []AgentCronJob{job, job}}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DeleteRlmHeartbeat("live", job.ID, now+1); err != nil {
		t.Fatal(err)
	}
	jobs, err := store.ListRlmHeartbeats("live", false)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("deleted heartbeat remains active: %+v, %v", jobs, err)
	}
}

func statusPtr(status RlmHeartbeatStatusUpdate) *RlmHeartbeatStatusUpdate { return &status }

func TestRlmHeartbeatUpdateDuplicatePersistedIDs(t *testing.T) {
	const now uint64 = 1_700_000_000_000
	path := t.TempDir() + "/jobs.json"
	store := NewAgentCronJobStore(path)
	job, err := store.CreateRlmHeartbeat(CreateAgentCronJobInput{
		ActiveSessionID: "live-1", SessionID: "session-1", SessionFile: "/work/session.jsonl", Cwd: "/work",
		Prompt: "first", ScheduleText: "every 10m", Now: new(now),
	})
	if err != nil {
		t.Fatal(err)
	}
	second := job
	second.Prompt = "second"
	if err := writeCronTestState(store, "", CronJobsState{Jobs: []AgentCronJob{job, second}}); err != nil {
		t.Fatal(err)
	}
	updatedAt := now + 1
	updated, err := store.UpdateRlmHeartbeat("live-1", job.ID, RlmHeartbeatUpdate{Status: statusPtr(RlmHeartbeatPause), Now: &updatedAt})
	if err != nil || updated == nil || updated.Prompt != "second" || updated.Status != JobStatusPaused {
		t.Fatalf("update: job=%+v err=%v", updated, err)
	}
	state, err := readCronTestState(store, "")
	if err != nil {
		t.Fatal(err)
	}
	jobs := state.Jobs
	if len(jobs) != 1 || jobs[0].Prompt != "second" || jobs[0].Status != JobStatusPaused {
		t.Fatalf("persisted jobs: %+v", jobs)
	}
}

func TestRlmHeartbeatEditAfterClockRollback(t *testing.T) {
	const now uint64 = 1_700_000_000_000
	store := NewAgentCronJobStore(t.TempDir() + "/jobs.json")
	job, err := store.CreateRlmHeartbeat(CreateAgentCronJobInput{
		ActiveSessionID: "live", SessionID: "session", SessionFile: "/work/session.jsonl", Cwd: "/work",
		Prompt: "check", ScheduleText: "every 10m", Now: new(now),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.UpdateRlmHeartbeat("live", job.ID, RlmHeartbeatUpdate{Status: statusPtr(RlmHeartbeatPause), Now: new(now - 1)})
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := store.ListRlmHeartbeats("live", false)
	if err != nil || len(jobs) != 1 || jobs[0].Status != JobStatusPaused || jobs[0].NextRunAt != nil {
		t.Fatalf("paused heartbeat not persisted: %+v, %v", jobs, err)
	}
}
