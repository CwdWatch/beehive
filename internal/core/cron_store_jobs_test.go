package core

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestSkippedOneShotRetriesInsteadOfCompleting(t *testing.T) {
	const now uint64 = 1_700_000_000_000
	store := NewAgentCronJobStore(t.TempDir() + "/jobs.json")
	job, err := store.Create(CreateAgentCronJobInput{ActiveSessionID: "live", SessionID: "s", SessionFile: "/s", Cwd: "/", Prompt: "check", ScheduleText: "in 1m", Now: ptrUint64(now)})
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

func TestListReadsSavedJobsWhileWriterHoldsLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scheduled-jobs.json")
	job := AgentCronJob{ID: "job", Status: JobStatusActive, ActiveSessionID: "live", SessionID: "session", SessionFile: "/session", Cwd: "/", Prompt: "run", Schedule: AgentCronSchedule{Kind: ScheduleKindOnce, Expression: "in 1m"}, CreatedAt: "now", UpdatedAt: "now"}
	if err := WriteJobsState(path, CronJobsState{Jobs: []AgentCronJob{job}}); err != nil {
		t.Fatal(err)
	}
	lock, err := AcquireLockDir(path, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	got, err := NewAgentCronJobStore(path).List()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []AgentCronJob{job}) {
		t.Fatalf("jobs = %#v, want saved job %#v", got, job)
	}
}
