package daemon

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

func TestLostExitMSMatchesRustFiniteNonNegativeContract(t *testing.T) {
	cases := []struct {
		raw  string
		want uint64
	}{{"garbage", DefaultLostExitMS}, {"-1", DefaultLostExitMS}, {"NaN", DefaultLostExitMS}, {"0", 0}, {"15000", 15000}, {"15000.5", 15000}, {" 15", DefaultLostExitMS}}
	for _, tc := range cases {
		if got := LostExitMS(tc.raw); got != tc.want {
			t.Errorf("LostExitMS(%q)=%d want %d", tc.raw, got, tc.want)
		}
	}
	if got := LostExitMSFrom(nil); got != DefaultLostExitMS {
		t.Fatalf("missing env override=%d", got)
	}
	if got := LostExitMS("+Inf"); got != DefaultLostExitMS {
		t.Fatalf("infinite override=%d", got)
	}
}
func TestSupervisorLostExitWindowReadsRustWorkerOverride(t *testing.T) {
	t.Setenv("BEEHIVE_INTERNAL_WORKER_SUPERVISOR_LOST_EXIT_MS", "15000.5")
	if got := SupervisorLostExitWindow(); got != 15*time.Second {
		t.Fatalf("supervisor-loss window = %v, want 15s", got)
	}
}

func TestSupervisorCheckCadenceOverrideControlsBothDelays(t *testing.T) {
	raw := "125"
	first, interval := SupervisorCheckCadence(&raw)
	if first != 125*time.Millisecond || interval != first {
		t.Fatalf("override cadence: %v, %v", first, interval)
	}
	invalid := "0"
	first, interval = SupervisorCheckCadence(&invalid)
	if first != FirstSupervisorCheck || interval != SupervisorCheckInterval {
		t.Fatalf("default cadence: %v, %v", first, interval)
	}
}

func TestSupervisorReachableRequiresSocketAcceptingConnections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "supervisor.sock")
	if SupervisorReachable(context.Background(), path, time.Second) {
		t.Fatal("missing socket was reachable")
	}
	listener, err := types.BindTransport(path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if !SupervisorReachable(context.Background(), path, time.Second) {
		t.Fatal("bound socket was not reachable")
	}
}
