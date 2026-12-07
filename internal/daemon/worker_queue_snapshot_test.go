package daemon

import (
	"encoding/json"
	"testing"
)

func TestQueueRestoreNullPriorityUsesLegacyDefaults(t *testing.T) {
	for _, tc := range []struct {
		name   string
		custom json.RawMessage
		want   QueuePriority
	}{
		{name: "plain", want: PriorityHuman},
		{name: "custom", custom: json.RawMessage(`{"role":"custom","customType":"notice"}`), want: PriorityBackground},
		{name: "null custom", custom: json.RawMessage(`null`), want: PriorityHuman},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := queueItemFromRecord(WorkerQueueItemRecord{Priority: json.RawMessage(`null`), CustomMessage: tc.custom})
			if item.Priority != tc.want {
				t.Fatalf("priority = %v, want %v", item.Priority, tc.want)
			}
		})
	}
}

func TestQueueSnapshotRoundTripKeepsOrderAndRecoveryFields(t *testing.T) {
	preview, key, admission := "label", "cron:1", "transient"
	core := NewSessionCore("active")
	core.Steering = []QueuedItem{{Message: "plain", Priority: PriorityHuman, Preview: &preview, QueueKey: &key, AdmissionID: &admission, QueueVisible: true, Policy: TurnDirect, Images: []PromptImage{{Data: "abc", MIMEType: "image/png"}}}}
	core.FollowUp = []QueuedItem{{Message: "injected", Priority: PriorityBackground, CustomMessage: json.RawMessage(`{"role":"custom","customType":"agent_message","details":{"message":"original"}}`), QueueVisible: false, Policy: TurnInjected}}
	snapshot := queueLanes(core)
	if len(snapshot.Steering) != 1 || len(snapshot.FollowUp) != 1 || snapshot.Steering[0].Message != "plain" || snapshot.FollowUp[0].Message != "injected" {
		t.Fatalf("snapshot lost lane order: %#v", snapshot)
	}
	if snapshot.Steering[0].Priority == nil || snapshot.Steering[0].QueueKey == nil {
		t.Fatal("snapshot must preserve priority and queue key")
	}
	journal := &WorkerRecoveryJournal{queueSnapshots: map[string]WorkerQueueSnapshotRecord{
		"active": {Steering: snapshot.Steering, FollowUp: snapshot.FollowUp, Suspended: true},
	}}
	steering, followUp, suspended, err := restoreQueueSnapshot(journal, "active")
	if err != nil || !suspended {
		t.Fatalf("restore suspended=%v err=%v", suspended, err)
	}
	if len(steering) != 1 || steering[0].Policy != TurnDirect || steering[0].AdmissionID != nil || len(steering[0].Images) != 1 {
		t.Fatalf("bad steering restore: %#v", steering)
	}
	if len(followUp) != 1 || followUp[0].Policy != TurnInjected || followUp[0].Priority != PriorityBackground || followUp[0].AgentMessage == nil || *followUp[0].AgentMessage != "original" {
		t.Fatalf("bad follow-up restore: %#v", followUp)
	}
}

// Serde treats a null optional custom_message as None, so it remains batchable.
func TestQueueRestoreNullCustomMessageBatchesAsPlainPrompt(t *testing.T) {
	records := parseSnapshotLane(json.RawMessage(`[{"message":"first","priority":"human","custom_message":null},{"message":"second","priority":"human"}]`))
	journal := &WorkerRecoveryJournal{queueSnapshots: map[string]WorkerQueueSnapshotRecord{
		"active": {Steering: records},
	}}
	steering, _, _, err := restoreQueueSnapshot(journal, "active")
	if err != nil {
		t.Fatal(err)
	}
	core := NewSessionCore("active")
	core.SteeringMode = "all"
	core.Steering = steering
	batch := gatherDeliveryBatch(core, LaneSteering)
	if len(batch) != 2 || batch[0].Message != "first" || batch[1].Message != "second" {
		t.Fatalf("restored plain prompts did not batch: %#v", batch)
	}
}
