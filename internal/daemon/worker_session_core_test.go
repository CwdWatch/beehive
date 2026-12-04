package daemon

import "testing"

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
