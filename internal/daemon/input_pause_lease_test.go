package daemon

import (
	"encoding/json"
	"testing"
)

func TestSupervisorPauseAcquireDedupeAndRelease(t *testing.T) {
	connection := NewClientConnectionState()
	table := &SupervisorPauseTable{}
	resolve := func(selector string) (string, string, error) { return "worker", "active", nil }
	forwarded := 0
	forward := func(worker, session, lease, owner string) (string, error) {
		forwarded++
		var tuple []string
		if err := json.Unmarshal([]byte(lease), &tuple); err != nil {
			t.Fatal(err)
		}
		if len(tuple) != 3 || tuple[0] != owner || tuple[1] != "client" || tuple[2] != "lease" {
			t.Fatalf("rewritten lease %q", lease)
		}
		return "pause-1", nil
	}
	got, err := AcquireSessionInputPause(connection, table, "requested", "lease", "client", resolve, forward)
	if err != nil || got.PauseID != "pause-1" {
		t.Fatalf("acquire: %+v, %v", got, err)
	}
	duplicate, err := AcquireSessionInputPause(connection, table, "requested", "lease", "client", resolve, forward)
	if err != nil || !duplicate.Reused || forwarded != 1 {
		t.Fatalf("dedupe: %+v, %v forwarded=%d", duplicate, err, forwarded)
	}
	released, err := ReleaseSessionInputPause(connection, table, "requested", "pause-1", func(string) bool { return true }, func(worker, session, id, owner string) error { return nil })
	if err != nil || released != PauseLeaseReleased {
		t.Fatalf("release: %v %v", released, err)
	}
}
