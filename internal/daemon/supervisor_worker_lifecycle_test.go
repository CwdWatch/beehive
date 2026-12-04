package daemon

import "testing"

func TestRecoveryJournalOwnerDeathRequiresEvidence(t *testing.T) {
	dead, alive := false, true
	old, current, same := "old", "current", "old"
	cases := []struct {
		name               string
		alive              *bool
		expected, observed *string
		want               bool
	}{
		{"unknown", nil, &old, &current, false},
		{"dead", &dead, &old, &old, true},
		{"alive reused pid", &alive, &old, &current, true},
		{"alive same process", &alive, &old, &same, false},
		{"alive missing identity", &alive, nil, &current, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RecoveryJournalOwnerIsGone(tc.alive, tc.expected, tc.observed); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
