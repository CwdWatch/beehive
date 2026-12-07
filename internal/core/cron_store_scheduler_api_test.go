package core

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestRecoverInterruptedDispatchesWriteFailureReturnsNoRecoveredJobs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.json")
	job := AgentCronJob{ID: "job", Status: JobStatusActive, ActiveSessionID: "live", SessionID: "session", SessionFile: "/session", Cwd: "/", Prompt: "run", Schedule: AgentCronSchedule{Kind: ScheduleKindOnce, Expression: "in 1m"}, CreatedAt: "now", UpdatedAt: "now"}
	state := CronJobsState{Jobs: []AgentCronJob{job}, Dispatches: []AgentCronDispatchRecord{{ID: "dispatch", JobID: job.ID, ClaimedAt: "now", ScheduledFor: "now"}}}
	if err := WriteJobsState(path, state); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(fmt.Sprintf("%s.tmp%d", path, os.Getpid()), 0700); err != nil {
		t.Fatal(err)
	}
	recovered, err := NewAgentCronJobStore(path).RecoverInterruptedDispatches(1700000000000)
	if err == nil || recovered != nil {
		t.Fatalf("recovery = %#v, %v; want nil and write error", recovered, err)
	}
	got := ReadJobsState(path)
	if len(got.Dispatches) != 1 || got.Jobs[0].Status != JobStatusActive {
		t.Fatalf("state changed after failed write: %#v", got)
	}
}
