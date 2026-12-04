package daemon

import "testing"

func TestWorkerConnectTimeoutUsesOnlyPositiveTrimmedOverride(t *testing.T) {
	t.Setenv(WorkerConnectTimeoutEnv, " 1200 ")
	if got := WorkerConnectTimeout(); got != 1200 {
		t.Fatalf("override=%d", got)
	}
	for _, raw := range []string{"", "0", "-1", "overflow999999999999999999999999999"} {
		t.Setenv(WorkerConnectTimeoutEnv, raw)
		if got := WorkerConnectTimeout(); got != DefaultWorkerConnectTimeoutMS {
			t.Errorf("%q => %d", raw, got)
		}
	}
}
