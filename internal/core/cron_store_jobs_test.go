package core

import (
	"testing"
)

func TestSkippedOneShotRetriesInsteadOfCompleting(t *testing.T) {
	const now uint64 = 1_700_000_000_000
	store := NewAgentCronJobStore(t.TempDir() + "/jobs.json")
	job, err := store.Create(CreateAgentCronJobInput{ActiveSessionID: "live", SessionID: "s", SessionFile: "/s", Cwd: "/", Prompt: "check", ScheduleText: "in 1m", Now: new(now)})
	if err != nil {
		t.Fatal(err)
	}
	due := now + 60_000
	dispatches, err := store.ClaimDue(due, due)
	if err != nil || len(dispatches) != 1 {
		t.Fatalf("claim: %+v %v", dispatches, err)
	}
	settled := due + 1
	updated, err := store.RecordDispatchResult(dispatches[0].ID, DispatchResultOptions{Now: &settled, Outcome: "skipped"})
	if err != nil || updated == nil || updated.ID != job.ID || updated.Status != JobStatusActive || updated.NextRunAt == nil {
		t.Fatalf("unadmitted one-shot must remain scheduled: %+v, %v", updated, err)
	}
}
