package types

import "testing"

func TestCollectClientEnvForwardsOnlyNonEmptyAllowlistedValues(t *testing.T) {
	source := map[string]string{"HERDR_ENV": "1", "HERDR_PANE_ID": "pane-1", "HERDR_SOCKET_PATH": "/tmp/herdr.sock", "HERDR_TAB_ID": "tab-1", "HERDR_WORKSPACE_ID": "ws-1", "HERDR_PI_IDLE_DEBOUNCE_MS": "10", "HERDR_PI_RETRY_GRACE_MS": "30", "OTHER_SECRET": "do-not-forward", "HERDR_PANE_ID_EMPTY": ""}
	got := CollectClientEnv(func(key string) (string, bool) { value, ok := source[key]; return value, ok })
	if len(got) != 7 || got["HERDR_ENV"] != "1" || got["HERDR_PANE_ID"] != "pane-1" || got["HERDR_SOCKET_PATH"] != "/tmp/herdr.sock" || got["HERDR_TAB_ID"] != "tab-1" || got["HERDR_WORKSPACE_ID"] != "ws-1" || got["HERDR_PI_IDLE_DEBOUNCE_MS"] != "10" || got["HERDR_PI_RETRY_GRACE_MS"] != "30" {
		t.Fatalf("collected env=%v", got)
	}
}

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

func TestHerdrAllowlistCannotBeModifiedByCallers(t *testing.T) {
	keys := HerdrClientEnvKeys()
	keys[0] = "UNSAFE"
	if got := FilterClientEnv(map[string]string{"HERDR_ENV": "1", "UNSAFE": "x"}); len(got) != 1 || got["HERDR_ENV"] != "1" {
		t.Fatalf("mutable allowlist exposed: %v", got)
	}
}
