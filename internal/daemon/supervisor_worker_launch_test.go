package daemon

import "testing"

func TestWorkerLaunchEnvironmentOverlayAndDepthRemoval(t *testing.T) {
	got := WorkerLaunchEnvironment(map[string]string{"base": "inherited", "replace": "base", "RLM_DEPTH": "7"}, map[string]string{"client": "yes", "replace": "client"}, map[string]string{"identity": "internal", "replace": "internal"})
	want := map[string]string{"base": "inherited", "client": "yes", "identity": "internal", "replace": "internal"}
	if len(got) != len(want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}
