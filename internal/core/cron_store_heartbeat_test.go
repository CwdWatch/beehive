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
