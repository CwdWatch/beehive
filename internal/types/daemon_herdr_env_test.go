package types

import "testing"

func TestFilterClientEnvReappliesUntrustedInputAllowlist(t *testing.T) {
	got := FilterClientEnv(map[string]string{"HERDR_PANE_ID": "pane-1", "HERDR_PI_IDLE_DEBOUNCE_MS": "10", "HERDR_PI_RETRY_GRACE_MS": "30", "HERDR_ENV": "", "OTHER_SECRET": "do-not-forward"})
	want := map[string]string{"HERDR_PANE_ID": "pane-1", "HERDR_PI_IDLE_DEBOUNCE_MS": "10", "HERDR_PI_RETRY_GRACE_MS": "30"}
	if len(got) != len(want) {
		t.Fatalf("filtered env=%v", got)
	}
	for key, value := range want {
		if got[key] != value {
			t.Fatalf("filtered env=%v", got)
		}
	}
}
