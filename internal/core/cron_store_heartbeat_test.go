package core

import (
	"testing"
)

func TestHeartbeatPauseEditResumeAndClear(t *testing.T) {
	const now uint64 = 1_700_000_000_000
	store := NewAgentCronJobStore(t.TempDir() + "/jobs.json")
	job, err := store.CreateHeartbeat(CreateAgentCronJobInput{
		ActiveSessionID: "live-1", SessionID: "session-1", SessionFile: "/work/session.jsonl", Cwd: "/work",
		Prompt: "continue", ScheduleText: "every 5m", Now: ptrUint64(now),
	})
	if err != nil {
		t.Fatal(err)
	}
	runTime := now + 1
	if _, err = store.RecordRunResult(job.ID, RecordRunOptions{Now: &runTime, Error: stringPtr("history")}); err != nil {
		t.Fatal(err)
	}
	paused, err := store.PauseHeartbeat("live-1", now+2)
	if err != nil {
		t.Fatal(err)
	}
	if paused == nil || paused.Status != JobStatusPaused || paused.NextRunAt != nil {
		t.Fatalf("unexpected pause result: %+v", paused)
	}
	label := " revised "
	edited, err := store.EditHeartbeat("live-1", job.ID, HeartbeatEdit{Prompt: " revised prompt ", ScheduleText: "every 2m", Label: &label, DeliveryMode: DeliveryModeFollowUp}, now+3)
	if err != nil {
		t.Fatal(err)
	}
	if edited == nil || edited.Status != JobStatusPaused || edited.NextRunAt != nil || edited.Prompt != "revised prompt" || edited.Label == nil || *edited.Label != "revised" || edited.RunCount != paused.RunCount || edited.LastError == nil || *edited.LastError != "history" {
		t.Fatalf("edit did not preserve paused history: %+v", edited)
	}
	resumed, err := store.ResumeHeartbeat("live-1", now+4)
	if err != nil {
		t.Fatal(err)
	}
	if resumed == nil || resumed.Status != JobStatusActive || resumed.NextRunAt == nil || resumed.ID != job.ID {
		t.Fatalf("unexpected resume result: %+v", resumed)
	}
	cleared, err := store.ClearHeartbeat("live-1", now+5)
	if err != nil {
		t.Fatal(err)
	}
	if cleared == nil || cleared.Status != JobStatusCancelled || cleared.NextRunAt != nil {
		t.Fatalf("unexpected clear result: %+v", cleared)
	}
	if got := store.GetHeartbeat("live-1"); got != nil {
		t.Fatalf("cancelled heartbeat should not be current: %+v", got)
	}
}

func TestHeartbeatChangeListenersTrackCatalog(t *testing.T) {
	const now uint64 = 1_700_000_000_000
	store := NewAgentCronJobStore(t.TempDir() + "/jobs.json")
	changes := 0
	store.OnHeartbeatChange(func() { changes++ })
	input := CreateAgentCronJobInput{
		ActiveSessionID: "live-1", SessionID: "session-1", SessionFile: "/work/session.jsonl", Cwd: "/work",
		Prompt: "continue", ScheduleText: "every 5m", Now: ptrUint64(now),
	}
	if _, err := store.Create(input); err != nil {
		t.Fatal(err)
	}
	if changes != 0 {
		t.Fatalf("non-heartbeat job notified listeners %d times", changes)
	}
	job, err := store.CreateHeartbeat(input)
	if err != nil {
		t.Fatal(err)
	}
	if changes != 1 {
		t.Fatalf("heartbeat creation notified listeners %d times, want 1", changes)
	}
	runTime := now + 1
	if _, err = store.RecordRunResult(job.ID, RecordRunOptions{Now: &runTime}); err != nil {
		t.Fatal(err)
	}
	// Run count and next run time are shown in the heartbeat list, so a run must refresh it.
	if changes != 2 {
		t.Fatalf("heartbeat run notified listeners %d times, want 2", changes)
	}
	if _, err = store.PauseHeartbeat("live-1", now+2); err != nil {
		t.Fatal(err)
	}
	if changes != 3 {
		t.Fatalf("heartbeat pause notified listeners %d times, want 3", changes)
	}
	if _, err = store.ResumeHeartbeat("live-1", now+3); err != nil {
		t.Fatal(err)
	}
	if changes < 4 {
		t.Fatalf("heartbeat resume notified listeners %d times, want at least 4", changes)
	}
	if got := store.GetHeartbeat("live-1"); got == nil || got.ID != job.ID {
		t.Fatalf("unexpected current heartbeat: %+v", got)
	}

	artifactStore := NewSessionArtifactCronJobStore()
	artifactDir := t.TempDir()
	if !artifactStore.RegisterSessionArtifact("session-2", artifactDir) {
		t.Fatal("failed to register session artifact")
	}
	artifactChanges := 0
	artifactStore.OnHeartbeatChange(func() { artifactChanges++ })
	artifactInput := CreateAgentCronJobInput{
		ActiveSessionID: "live-2", SessionID: "session-2", SessionFile: "/work/session-2.jsonl", Cwd: "/work",
		Prompt: "continue", ScheduleText: "every 5m", Now: ptrUint64(now),
	}
	artifactJob, err := artifactStore.CreateHeartbeat(artifactInput)
	if err != nil {
		t.Fatal(err)
	}
	if artifactChanges != 1 {
		t.Fatalf("artifact heartbeat creation notified listeners %d times, want 1", artifactChanges)
	}
	artifactJob.Prompt = "updated"
	artifactJob.UpdatedAt = IsoFromMillis(now + 1)
	if err = artifactStore.WriteJobsSessionArtifacts([]AgentCronJob{artifactJob}); err != nil {
		t.Fatal(err)
	}
	if artifactChanges != 2 {
		t.Fatalf("artifact heartbeat edit notified listeners %d times, want 2", artifactChanges)
	}
}
