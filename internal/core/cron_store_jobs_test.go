package core

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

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
