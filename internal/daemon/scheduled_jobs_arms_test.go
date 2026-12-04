package daemon

import (
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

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
