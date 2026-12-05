package daemon

import (
	"testing"
	"time"
)

func TestCompactAutoRefineWaitsForSettledTurnAndPreservesPendingDuringCooldown(t *testing.T) {
	var review CompactAutoRefine
	now := time.Unix(100, 0)
	review.Arm()
	if !review.Pending() {
		t.Fatal("arming should set pending")
	}
	if review.Consume(now) {
		t.Fatal("review consumed before a settled turn")
	}
	review.NoteSettledTurn()
	if !review.Consume(now) {
		t.Fatal("review should consume after a settled turn")
	}
	if review.Pending() {
		t.Fatal("consumption should clear pending")
	}

	review.Arm()
	review.NoteSettledTurn()
	review.Decline(now, time.Minute)
	if review.Pending() {
		t.Fatal("decline should clear pending")
	}
	review.Arm()
	if review.Consume(now.Add(30 * time.Second)) {
		t.Fatal("cooldown should hold review")
	}
	if !review.Pending() {
		t.Fatal("cooldown should preserve pending for retry")
	}
	if review.Consume(now.Add(time.Minute)) {
		t.Fatal("review should wait for a settled turn after cooldown")
	}
	review.NoteSettledTurn()
	if !review.Consume(now.Add(time.Minute)) {
		t.Fatal("review should consume after cooldown and a settled turn")
	}
}
