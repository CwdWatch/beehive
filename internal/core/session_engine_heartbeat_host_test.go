package core

import "testing"

func TestRlmHeartbeatHostCreateUsesRecurringScheduleAndDeliveryMode(t *testing.T) {
	store := NewAgentCronJobStore(t.TempDir() + "/jobs.json")
	binding := SessionBinding{SessionID: "session-1", SessionFile: "/work/session.jsonl", Cwd: "/work"}
	created, err := HandleRlmHeartbeatHostRequest("rlm_heartbeat.create", map[string]any{
		"instruction": "check", "interval": "every 10m", "delivery_mode": "follow_up",
	}, store, "live-1", binding)
	if err != nil {
		t.Fatal(err)
	}
	heartbeat := created.Response["heartbeat"].(map[string]any)
	if heartbeat["delivery_mode"] != DeliveryModeFollowUp || created.Mutation == nil || created.Mutation.Job.DeliveryMode == nil || *created.Mutation.Job.DeliveryMode != DeliveryModeFollowUp {
		t.Fatalf("create did not preserve delivery mode: %+v", created)
	}
	jobs, err := NewAgentCronJobStore(store.FilePath).ListRlmHeartbeats("live-1", false)
	if err != nil || len(jobs) != 1 || jobs[0].DeliveryMode == nil || *jobs[0].DeliveryMode != DeliveryModeFollowUp {
		t.Fatalf("persisted heartbeat: %+v, %v", jobs, err)
	}
	_, err = HandleRlmHeartbeatHostRequest("rlm_heartbeat.create", map[string]any{
		"instruction": "check", "interval": "in 10m",
	}, store, "live-1", binding)
	if err == nil {
		t.Fatal("one-shot heartbeat accepted")
	}
}
