package daemon

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

func TestBackgroundWakePauseAndPriorityOverride(t *testing.T) {
	core := NewSessionCore("s")
	for i := uint32(1); i <= ignoredWakeLimit; i++ {
		reached := core.SettleBackgroundWake(1)
		if reached != (i == ignoredWakeLimit) {
			t.Fatalf("settle %d reported %v", i, reached)
		}
	}
	if !core.HoldsBackgroundWakes() {
		t.Fatal("background wake should be held")
	}
	core.setQueue(LaneSteering, []QueuedItem{{Priority: PriorityHuman}})
	if core.HoldsBackgroundWakes() {
		t.Fatal("human item must wake paused queue")
	}
	core.setQueue(LaneSteering, nil)
	core.InboxReadSincePickup = true
	if core.SettleBackgroundWake(1) {
		t.Fatal("read mail counted as ignored wake")
	}
}

func TestCompactionClockCountsResidentSegmentOnly(t *testing.T) {
	base := time.Now()
	core := NewSessionCore("s")
	core.RestoreCompactionClock(40, nil)
	core.StartCompactionClockAt(base)
	wall := uint64(1000)
	active, since := core.CompactionClockAt(base.Add(10*time.Millisecond), wall)
	if active != 50 || since == nil || *since != wall {
		t.Fatalf("clock = %d, %v", active, since)
	}
	core.stopCompactionClockAt(base.Add(15 * time.Millisecond))
	active, since = core.CompactionClockAt(base.Add(time.Hour), wall)
	if active != 55 || since != nil {
		t.Fatalf("settled clock = %d, %v", active, since)
	}
	core.StartCompactionClockAt(base.Add(time.Second))
	epoch := "new"
	core.ResetCompactionClockAt(&epoch, base.Add(time.Second+7*time.Millisecond))
	active, _ = core.CompactionClockAt(base.Add(time.Second+12*time.Millisecond), wall)
	if active != 5 || core.CompactionEpochID() == nil || *core.CompactionEpochID() != epoch {
		t.Fatalf("reset clock = %d, epoch %v", active, core.CompactionEpochID())
	}
}

func TestCompactionClockSaturates(t *testing.T) {
	base := time.Now()
	core := NewSessionCore("s")
	core.RestoreCompactionClock(^uint64(0)-1, nil)
	core.StartCompactionClockAt(base)
	active, _ := core.CompactionClockAt(base.Add(2*time.Millisecond), 1000)
	if active != ^uint64(0) {
		t.Fatalf("active clock wrapped: %d", active)
	}
	core.stopCompactionClockAt(base.Add(2 * time.Millisecond))
	if core.CompactionActiveMS != ^uint64(0) {
		t.Fatalf("settled clock wrapped: %d", core.CompactionActiveMS)
	}
}

func TestSessionEventPayloadUsesCanonicalMetadata(t *testing.T) {
	core := NewSessionCore("session-a")
	core.Generation = "generation-b"
	payload, err := core.SessionEventPayload(json.RawMessage(`{"type":"agent_start"}`))
	if err != nil {
		t.Fatal(err)
	}
	var frame struct {
		Meta struct {
			ID              string                   `json:"id"`
			Protocol        types.DaemonProtocolInfo `json:"protocol"`
			ActiveSessionID string                   `json:"activeSessionId"`
			Sequence        uint64                   `json:"sequence"`
			Cursor          struct {
				Generation string `json:"generation"`
				Sequence   uint64 `json:"sequence"`
			} `json:"cursor"`
			EmittedAt string `json:"emittedAt"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(payload, &frame); err != nil {
		t.Fatal(err)
	}
	m := frame.Meta
	if m.ID != "session-a:1" || m.Protocol != CurrentProtocolInfo() || m.ActiveSessionID != "session-a" || m.Sequence != 1 || m.Cursor.Generation != "generation-b" || m.Cursor.Sequence != 1 || m.EmittedAt == "" {
		t.Fatalf("metadata: %s", payload)
	}
}

func TestSessionCoreSequenceAndEnqueue(t *testing.T) {
	core := NewSessionCore("s")
	if core.NextEventSequence() != 1 || core.NextEventSequence() != 2 {
		t.Fatal("event sequence did not increment")
	}
	core.Enqueue(LaneSteering, QueuedItem{Message: "background", Priority: PriorityBackground})
	core.Enqueue(LaneSteering, QueuedItem{Message: "human", Priority: PriorityHuman})
	if core.steeringItems()[0].Message != "human" {
		t.Fatal("enqueue did not honor priority")
	}
}

func TestEnqueueOwnsQueuedPayload(t *testing.T) {
	core := NewSessionCore("s")
	payload := []byte(`{"role":"custom","customType":"before"}`)
	preview := "before"
	core.Enqueue(LaneSteering, QueuedItem{CustomMessage: payload, Preview: &preview})
	payload[34] = 'x'
	preview = "after"
	if string(core.steeringItems()[0].CustomMessage) != `{"role":"custom","customType":"before"}` || *core.steeringItems()[0].Preview != "before" {
		t.Fatal("queued item aliases caller memory")
	}
}
