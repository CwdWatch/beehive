package daemon

import "testing"

func TestQueueModeMatchesTurnLoopWireValues(t *testing.T) {
	tests := []struct {
		value string
		want  QueueMode
		ok    bool
	}{
		{"all", QueueAll, true},
		{"one-at-a-time", QueueOneAtATime, true},
		{"latest", "", false},
		{"ALL", "", false},
		{"", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			got, ok := queueMode(tt.value)
			if got != tt.want || ok != tt.ok {
				t.Fatalf("queueMode(%q) = (%q, %v), want (%q, %v)", tt.value, got, ok, tt.want, tt.ok)
			}
		})
	}
}
