package daemon

import "testing"

// A busy session gets new steering at every turn boundary; a queued follow-up (for example a
// prompt another agent sent with rlm.session.prompt) was never delivered.
func TestFollowUpIsNotStarvedBySteering(t *testing.T) {
	core := &SessionCore{}
	core.setQueue(LaneFollowUp, []QueuedItem{{Message: "follow-up"}})
	var lanes []Lane
	for range 3 {
		core.setQueue(LaneSteering, []QueuedItem{{Message: "notice"}})
		lane := nextDeliveryLane(core)
		lanes = append(lanes, lane)
		if lane == LaneFollowUp {
			core.setQueue(LaneFollowUp, nil)
		}
	}
	if lanes[0] != LaneSteering || lanes[1] != LaneFollowUp || lanes[2] != LaneSteering {
		t.Fatalf("lanes = %v, want steering, follow-up, steering", lanes)
	}
}
