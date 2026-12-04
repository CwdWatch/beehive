package types

import (
	"reflect"
	"testing"
)

func TestIncidentWorkerClassificationAndDedup(t *testing.T) {
	sock := `\\.\pipe\worker-abc-def012345678.sock`
	wid := WorkerIDFromSocketPath(&sock)
	if wid == nil || *wid != "def012345678" {
		t.Fatalf("worker id: %v", wid)
	}
	e := IncidentLogEntry{TimeMs: 1, Level: "warn", Component: "coding-agent.daemon", Msg: "Beehive daemon listening on /tmp/x", SocketPath: &sock}
	ev := ClassifyIncidentEntry(e, WorkerPidMap{})
	if ev == nil || ev.EventClass != "worker-start" || ev.Subject != "worker def012345678" {
		t.Fatalf("event: %#v", ev)
	}
	other := e
	other.Component = "coding-agent.daemon-supervisor"
	other.Msg = "Session worker def012345678 stderr: Beehive daemon listening on /tmp/x"
	got := CollectIncidentEvents([]IncidentLogEntry{e, other}, WorkerPidMap{})
	if len(got) != 1 {
		t.Fatalf("cross-source duplicates = %d", len(got))
	}
	got = CollectIncidentEvents([]IncidentLogEntry{e, e}, WorkerPidMap{})
	if len(got) != 2 {
		t.Fatalf("same-source repeat = %d", len(got))
	}
}
func TestIncidentRecoveryBreakdown(t *testing.T) {
	n, s := recoveryBreakdown("z, b, a, z, c, b, d, e")
	if n != 8 || s != "b x2, z x2, a x1, c x1, +2 more" {
		t.Fatalf("%d %q", n, s)
	}
}
func TestIncidentAnomalyBurstAndDuration(t *testing.T) {
	if FormatIncidentDuration(90500) != "1m31s" {
		t.Fatal(FormatIncidentDuration(90500))
	}
	events := []IncidentEvent{{TimeMs: 1, Severity: IncidentSeverityWarn, Category: IncidentCategorySupervisor, EventClass: "timeout", Subject: "session s"}, {TimeMs: 2, Severity: IncidentSeverityWarn, Category: IncidentCategorySupervisor, EventClass: "timeout", Subject: "session s"}}
	got := ComputeIncidentAnomalies(events)
	if len(got) != 1 || got[0].Category != IncidentCategoryAnomaly {
		t.Fatalf("%#v", got)
	}
	if !reflect.DeepEqual(LatestIncidentStallTimeoutBySubject(events), map[string]int64{"session s": 2}) {
		t.Fatal("latest timeout map")
	}
}
