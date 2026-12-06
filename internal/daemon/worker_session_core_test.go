package daemon

import (
	"testing"
	"time"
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
	core.Steering = []QueuedItem{{Priority: PriorityHuman}}
	if core.HoldsBackgroundWakes() {
		t.Fatal("human item must wake paused queue")
	}
	core.Steering = nil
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

func TestSessionCoreSequenceAndEnqueue(t *testing.T) {
	core := NewSessionCore("s")
	if core.NextEventSequence() != 1 || core.NextEventSequence() != 2 {
		t.Fatal("event sequence did not increment")
	}
	core.Enqueue(LaneSteering, QueuedItem{Message: "background", Priority: PriorityBackground})
	core.Enqueue(LaneSteering, QueuedItem{Message: "human", Priority: PriorityHuman})
	if core.Steering[0].Message != "human" {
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
	if string(core.Steering[0].CustomMessage) != `{"role":"custom","customType":"before"}` || *core.Steering[0].Preview != "before" {
		t.Fatal("queued item aliases caller memory")
	}
}
