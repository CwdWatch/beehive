package core

import (
	"path/filepath"
	"testing"
)

func TestRecoverInterruptedDispatchesWriteFailureReturnsNoRecoveredJobs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.json")
	job := AgentCronJob{ID: "job", Status: JobStatusActive, ActiveSessionID: "live", SessionID: "session", SessionFile: "/session", Cwd: "/", Prompt: "run", Schedule: AgentCronSchedule{Kind: ScheduleKindOnce, Expression: "in 1m"}, CreatedAt: "now", UpdatedAt: "now"}
	state := CronJobsState{Jobs: []AgentCronJob{job}, Dispatches: []AgentCronDispatchRecord{{ID: "dispatch", JobID: job.ID, ClaimedAt: "now", ScheduledFor: "now"}}}
	store := NewAgentCronJobStore(path)
	if err := writeCronTestState(store, "", state); err != nil {
		t.Fatal(err)
	}
	d, err := store.databaseForPaths([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`CREATE TRIGGER reject_cron_delete BEFORE DELETE ON cron_jobs BEGIN SELECT RAISE(ABORT, 'write rejected'); END`); err != nil {
		t.Fatal(err)
	}
	recovered, err := store.RecoverInterruptedDispatches(1700000000000)
	if err == nil || recovered != nil {
		t.Fatalf("recovery = %#v, %v; want nil and write error", recovered, err)
	}
	got, err := readCronTestState(store, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Dispatches) != 1 || got.Jobs[0].Status != JobStatusActive {
		t.Fatalf("state changed after failed write: %#v", got)
	}
}
