package daemon

import (
	"testing"
	"time"
)

// An idle session with an active goal used to stay idle forever after a restart or a missed retry.
func TestGoalWatchdogDue(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state goalWatchdogState
		want  bool
	}{
		{"idle goal resumes", goalWatchdogState{goalActive: true, idleFor: goalIdleRetryAfter}, true},
		{"just ended", goalWatchdogState{goalActive: true, idleFor: time.Second}, false},
		{"no goal", goalWatchdogState{idleFor: time.Hour}, false},
		{"busy", goalWatchdogState{goalActive: true, busy: true, idleFor: time.Hour}, false},
		{"input queued", goalWatchdogState{goalActive: true, queued: true, idleFor: time.Hour}, false},
		{"child working, soon", goalWatchdogState{goalActive: true, childBusy: true, idleFor: time.Minute}, false},
		{"child working, first check after start", goalWatchdogState{goalActive: true, childBusy: true, sinceStart: true, idleFor: goalIdleRetryAfter}, true},
		{"child working, long", goalWatchdogState{goalActive: true, childBusy: true, idleFor: goalChildBusyInterval}, true},
	} {
		if got := goalWatchdogDue(tc.state); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
