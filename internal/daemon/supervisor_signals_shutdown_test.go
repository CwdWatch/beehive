package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

type shutdownResidentTest struct {
	tombstone error
	calls     *[]string
}

func (r shutdownResidentTest) RetireStopped() { *r.calls = append(*r.calls, "retire") }
func (r shutdownResidentTest) PersistStopTombstone(context.Context) error {
	*r.calls = append(*r.calls, "tombstone")
	return r.tombstone
}
func (r shutdownResidentTest) RouteShutdown(context.Context) error {
	*r.calls = append(*r.calls, "route")
	return nil
}
func (r shutdownResidentTest) RetireAfterStop(context.Context, bool) {
	*r.calls = append(*r.calls, "after")
}

type shutdownControllerTest struct {
	rows  []ShutdownResident
	calls []string
}

func (c *shutdownControllerTest) ShutdownResidents() []ShutdownResident { return c.rows }
func (c *shutdownControllerTest) LogShutdown(string)                    {}
func (c *shutdownControllerTest) BroadcastShutdown(json.RawMessage) {
	c.calls = append(c.calls, "broadcast")
}
func (c *shutdownControllerTest) ClearShutdownRegistry() { c.calls = append(c.calls, "clear") }
func (c *shutdownControllerTest) PublishAcceptExit()     { c.calls = append(c.calls, "accept-exit") }
func (c *shutdownControllerTest) NotifyShutdownDone()    { c.calls = append(c.calls, "notify") }
func TestShutdownTombstonePrecedesRouteAndFailureLeavesWorkerUntouched(t *testing.T) {
	calls := []string{}
	controller := &shutdownControllerTest{rows: []ShutdownResident{shutdownResidentTest{calls: &calls}, shutdownResidentTest{tombstone: errors.New("disk"), calls: &calls}}}
	gates := &ShutdownGates{}
	gates.BeginShutdown(context.Background(), controller)
	want := []string{"retire", "tombstone", "route", "after", "retire", "tombstone"}
	if len(calls) != len(want) {
		t.Fatalf("calls %v", calls)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("calls %v", calls)
		}
	}
	if len(controller.calls) != 3 || controller.calls[0] != "clear" || controller.calls[1] != "accept-exit" || controller.calls[2] != "notify" {
		t.Fatalf("completion sequence: %v", controller.calls)
	}
}
func TestDaemonClosingShutdownFrame(t *testing.T) {
	if got := string(DaemonClosingShutdownEvent()); got != "{\"type\":\"daemon_closing\",\"reason\":\"shutdown\"}" {
		t.Fatalf("frame %s", got)
	}
}
