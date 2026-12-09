package daemon

import (
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestInvalidHeartbeatUpdateDoesNotCancel(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "live"}, nil)
	w.Core.Created = true
	store := &workerCronJobStore{AgentCronJobStore: core.NewAgentCronJobStore(t.TempDir() + "/jobs.json")}
	hooks := NewQueueHooks(w)
	w.scheduled = &workerScheduledJobs{store: store, hooks: hooks, jobs: NewScheduledJobs(store, hooks)}
	job, err := w.scheduled.store.CreateHeartbeat(core.CreateAgentCronJobInput{ActiveSessionID: "live", SessionID: "s", SessionFile: "/s", Cwd: "/", Prompt: "check", ScheduleText: "every 5m"})
	if err != nil {
		t.Fatal(err)
	}
	w.handleHeartbeatUpdate(map[string]any{"activeSessionId": "live", "action": "typo"})
	jobs, err := w.scheduled.store.List()
	if err != nil || len(jobs) != 1 || jobs[0].Status != core.JobStatusActive {
		t.Fatalf("invalid update cancelled heartbeat %s: %+v, %v", job.ID, jobs, err)
	}
}

func TestInvalidHeartbeatManageDoesNotResume(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "live"}, nil)
	w.Core.Created = true
	store := &workerCronJobStore{AgentCronJobStore: core.NewAgentCronJobStore(t.TempDir() + "/jobs.json")}
	hooks := NewQueueHooks(w)
	w.scheduled = &workerScheduledJobs{store: store, hooks: hooks, jobs: NewScheduledJobs(store, hooks)}
	job, err := store.CreateHeartbeat(core.CreateAgentCronJobInput{ActiveSessionID: "live", SessionID: "s", SessionFile: "/s", Cwd: "/", Prompt: "check", ScheduleText: "every 5m"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ManageHeartbeat("live", job.ID, core.HeartbeatManagementPause, core.NowMillis()); err != nil {
		t.Fatal(err)
	}
	w.handleHeartbeatManage(map[string]any{"activeSessionId": "live", "jobId": job.ID, "action": "typo"})
	jobs, err := store.List()
	if err != nil || len(jobs) != 1 || jobs[0].Status != core.JobStatusPaused {
		t.Fatalf("invalid action resumed heartbeat: %+v, %v", jobs, err)
	}
}

func TestScheduledJobSelected(t *testing.T) {
	active := core.AgentCronJob{ActiveSessionID: "session-a", Status: core.JobStatusActive}
	paused := core.AgentCronJob{ActiveSessionID: "session-b", Status: core.JobStatusPaused}
	cancelled := core.AgentCronJob{ActiveSessionID: "session-a", Status: core.JobStatusCancelled}
	selector := ""
	if !scheduledJobSelected(active, false, nil) || scheduledJobSelected(paused, false, &selector) || scheduledJobSelected(cancelled, false, nil) || !scheduledJobSelected(cancelled, true, nil) {
		t.Fatal("cron selector/status cut did not match the scheduled-jobs protocol")
	}
}

func TestScheduledSessionHeartbeat(t *testing.T) {
	session := "session-a"
	source := "heartbeat"
	active := core.AgentCronJob{ActiveSessionID: session, Source: &source, Status: core.JobStatusActive}
	paused := core.AgentCronJob{ActiveSessionID: session, Source: &source, Status: core.JobStatusPaused}
	runtimeHeartbeat := active
	runtimeSource := "rlm_heartbeat"
	runtimeHeartbeat.Source = &runtimeSource
	cancelled := active
	cancelled.Status = core.JobStatusCancelled
	if !scheduledSessionHeartbeat(active, session) || !scheduledSessionHeartbeat(paused, session) || scheduledSessionHeartbeat(runtimeHeartbeat, session) || scheduledSessionHeartbeat(cancelled, session) {
		t.Fatal("heartbeat lookup must return only active or paused user heartbeats for the requested session")
	}
}

func TestScheduledUpdatedAtMillis(t *testing.T) {
	if scheduledUpdatedAtMillis("10") <= scheduledUpdatedAtMillis("9") {
		t.Fatal("numeric timestamps must compare numerically")
	}
	if scheduledUpdatedAtMillis("2026-12-04T00:00:00Z") != scheduledUpdatedAtMillis("2026-12-04T00:00:00.000Z") {
		t.Fatal("equivalent ISO timestamps must compare equally")
	}
}
