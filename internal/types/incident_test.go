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

func TestPortedRustClassifierFixtures(t *testing.T) {
	path := "/tmp/beehive/worker-abcdef123456-5b1d3aeb91ee.sock"
	pid := int64(100)
	socket := path
	start := IncidentLogEntry{TimeMs: 1000, Level: "info", Component: "coding-agent.daemon", Msg: "Beehive daemon listening on /tmp/worker.sock", SocketPath: &socket, Pid: &pid, Fields: NewOrderedObject()}
	provider := IncidentLogEntry{TimeMs: 2000, Level: "error", Component: "ai.provider", Msg: "provider stream failure", Pid: &pid, Fields: NewOrderedObject()}
	provider.Fields.Set("kind", []byte(`"rate_limit"`))
	provider.Fields.Set("status", []byte(`429`))
	events := CollectIncidentEvents([]IncidentLogEntry{start, provider}, CollectWorkerPidMap([]IncidentLogEntry{start, provider}))
	var summary string
	for _, e := range events {
		if e.EventClass == "provider" {
			summary = e.Summary
		}
	}
	if summary != "provider stream failure (rate_limit 429) for worker 5b1d3aeb91ee" {
		t.Fatal(summary)
	}
	cases := []struct {
		msg, class, summary string
		severity            IncidentSeverity
	}{{"Supervisor command attach failed: Error: Timed out waiting for daemon worker response to attach", "timeout", "command attach failed: timed out waiting for worker response", IncidentSeverityError}, {"Supervisor command send_message failed: Error: Session worker is starting", "command-failure", "command send_message failed: session worker is starting", IncidentSeverityWarn}, {"Supervisor command send_message failed: Error: the update is preparing an update for install", "command-failure", "command send_message failed: update restart in preparation", IncidentSeverityInfo}, {"Supervisor command send_message failed: Error: Session worker is recovering", "command-failure", "command send_message failed: session worker is recovering", IncidentSeverityWarn}, {"Supervisor command send_message failed: Error: Unknown active session: aabbccddeeff", "command-failure", "command send_message failed: unknown active session aabbccddeeff", IncidentSeverityWarn}}
	for _, c := range cases {
		e := IncidentLogEntry{Level: "warn", Component: "coding-agent.daemon-supervisor", Msg: c.msg, Fields: NewOrderedObject()}
		got := ClassifyIncidentEntry(e, WorkerPidMap{})
		if got == nil || got.EventClass != c.class || got.Summary != c.summary || got.Severity != c.severity {
			t.Fatalf("%s => %#v", c.msg, got)
		}
	}
	e := IncidentLogEntry{Component: "coding-agent.daemon-supervisor", Msg: `Session worker 5b1d3aeb91ee stderr: Passivated idle child sessionId=feedface1234 name="" idleMinutes=5`}
	got := ClassifyIncidentEntry(e, WorkerPidMap{})
	if got == nil || got.Summary != "passivated idle child session feedface1234 (idle 5m)" || !reflect.DeepEqual(got.Tokens, []string{"5b1d3aeb91ee", "feedface1234"}) {
		t.Fatalf("%#v", got)
	}
}

func TestIncidentTimestampDateParseSubset(t *testing.T) {
	cases := map[string]int64{"2026-09-10": 1788998400000, "2026-09-10T20:00Z": 1789070400000, "2026-09-10T20:00:00.7654+02:00": 1789063200765, "2026-09-10T20:00-0700": 1789095600000}
	for s, want := range cases {
		got := TimestampToMs(s)
		if got == nil || *got != want {
			t.Fatalf("%s: got %v want %d", s, got, want)
		}
	}
	if TimestampToMs("2026-02-31") != nil || TimestampToMs("not a date") != nil {
		t.Fatal("accepted invalid date")
	}
}
