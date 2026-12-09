package daemon

import (
	"testing"
	"time"
)

func TestTurnStalled(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name      string
		busy      bool
		lastWrite time.Time
		want      bool
	}{
		{"busy and silent", true, now.Add(-turnStallAfter), true},
		{"busy and recent", true, now.Add(-time.Minute), false},
		{"idle", false, now.Add(-time.Hour), false},
	} {
		if got := turnStalled(tc.busy, tc.lastWrite, now); got != tc.want {
			t.Errorf("%s: got %v", tc.name, got)
		}
	}
}
