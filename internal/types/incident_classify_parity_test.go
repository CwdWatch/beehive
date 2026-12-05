package types

import (
	"fmt"
	"reflect"
	"testing"
)

func TestWorkerPIDOwnerTimeline(t *testing.T) {
	p1, p2 := int64(4), int64(4)
	s1 := "/tmp/worker-abc-111111111111.sock"
	s2 := "/tmp/worker-def-222222222222.sock"
	entries := []IncidentLogEntry{{TimeMs: 10, SocketPath: &s1, Pid: &p1}, {TimeMs: 20, SocketPath: &s2, Pid: &p2}}
	owners := CollectWorkerPidMap(entries)
	before := IncidentLogEntry{TimeMs: 9, Pid: &p1}
	if workerForPid(owners, before.Pid, before.TimeMs) != nil {
		t.Fatal("later sighting owns earlier failure")
	}
	at := IncidentLogEntry{TimeMs: 15, Pid: &p1}
	if id := workerForPid(owners, at.Pid, at.TimeMs); id == nil || *id != "111111111111" {
		t.Fatalf("owner at time 15 = %v", id)
	}
	at.TimeMs = 25
	if id := workerForPid(owners, at.Pid, at.TimeMs); id == nil || *id != "222222222222" {
		t.Fatalf("owner at time 25 = %v", id)
	}
}
func TestUnknownWorkerDiagnosticsFeedAnomalySubject(t *testing.T) {
	socket := "/tmp/worker-abc-aaaaaaaaaaaa.sock"
	pid := int64(10)
	entries := []IncidentLogEntry{}
	for i := 1; i <= 3; i++ {
		entries = append(entries, IncidentLogEntry{TimeMs: int64(i) * 60000, Level: "warn", Component: "coding-agent.daemon", Msg: fmt.Sprintf("unrecognized worker diagnostic %d", i), SocketPath: &socket, Pid: &pid})
	}
	events := CollectIncidentEvents(entries, CollectWorkerPidMap(entries))
	for _, e := range events {
		if e.Subject != "worker aaaaaaaaaaaa" {
			t.Fatalf("subject %q", e.Subject)
		}
	}
	anomalies := ComputeIncidentAnomalies(events)
	found := false
	for _, e := range anomalies {
		if e.Subject == "worker aaaaaaaaaaaa" && e.Summary == "worker aaaaaaaaaaaa: 3 warnings/errors over 2m" {
			found = true
		}
	}
	if !found {
		t.Fatalf("anomalies %#v", anomalies)
	}
}
func TestCrashDiagnosticWithoutWorkerID(t *testing.T) {
	entry := IncidentLogEntry{TimeMs: 42, Level: "warn", Component: "coding-agent.daemon-supervisor", Msg: "uncaught exception: Error: crash"}
	got := ClassifyIncidentEntry(entry, WorkerPidMap{})
	want := &IncidentEvent{TimeMs: 42, Severity: IncidentSeverityCritical, Category: IncidentCategorySupervisor, EventClass: "worker-crash", Subject: "worker", Summary: "worker crashed: uncaught exception: Error: crash"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("event = %#v, want %#v", got, want)
	}
}

func TestIncidentClassifierTrimsFirstLineBeforeMatching(t *testing.T) {
	entry := IncidentLogEntry{TimeMs: 45, Level: "info", Component: "coding-agent.daemon-supervisor", Msg: "  Recovered worker aabb  \r\nignored"}
	got := ClassifyIncidentEntry(entry, WorkerPidMap{})
	want := &IncidentEvent{TimeMs: 45, Severity: IncidentSeverityInfo, Category: IncidentCategoryRecovery, EventClass: "recovery-replay", Subject: "worker aabb", Summary: "worker aabb recovered", Tokens: []string{"aabb"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("event = %#v, want %#v", got, want)
	}
	if got := truncateText("  abcde  ", 3); got != "abc..." {
		t.Fatalf("truncateText = %q", got)
	}
}

func TestRecoverySummariesMatchRust(t *testing.T) {
	cases := []struct {
		msg, class, summary string
		severity            IncidentSeverity
	}{
		{"Could not adopt worker aabb: Error: failed", "recovery-failure", "could not adopt worker aabb: failed", IncidentSeverityWarn},
		{"Could not recover worker aabb: Error: failed", "recovery-failure", "could not recover worker aabb: failed", IncidentSeverityError},
		{"Worker aabb is unresponsive; parked failed after 4 probe rounds", "recovery-failure", "Worker aabb is unresponsive; parked failed after 4 probe rounds", IncidentSeverityError},
		{"Reclaimed stale registration for stopped worker aabb", "recovery-action", "reclaimed stale registration for stopped worker aabb", IncidentSeverityInfo},
	}
	for _, tc := range cases {
		entry := IncidentLogEntry{TimeMs: 44, Level: "warn", Component: "coding-agent.daemon-supervisor", Msg: tc.msg}
		got := ClassifyIncidentEntry(entry, WorkerPidMap{})
		want := &IncidentEvent{TimeMs: 44, Severity: tc.severity, Category: IncidentCategoryRecovery, EventClass: tc.class, Subject: "worker aabb", Summary: tc.summary, Tokens: []string{"aabb"}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: event = %#v, want %#v", tc.msg, got, want)
		}
	}
}

func TestProviderFailureNullFieldsMatchRust(t *testing.T) {
	entry := IncidentLogEntry{TimeMs: 43, Level: "error", Component: "ai.provider", Msg: "provider stream failure", Fields: NewOrderedObject()}
	entry.Fields.Set("kind", []byte("null"))
	entry.Fields.Set("status", []byte("null"))
	got := ClassifyIncidentEntry(entry, WorkerPidMap{})
	want := &IncidentEvent{TimeMs: 43, Severity: IncidentSeverityError, Category: IncidentCategoryAnomaly, EventClass: "provider", Subject: "provider", Summary: "provider stream failure (unknown) for provider"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("event = %#v, want %#v", got, want)
	}
}

func TestProviderFailureWithTrailingLinesUsesGenericSummary(t *testing.T) {
	entry := IncidentLogEntry{TimeMs: 46, Level: "error", Component: "ai.provider", Msg: "provider stream failure\nextra", Fields: NewOrderedObject()}
	entry.Fields.Set("kind", []byte(`"rate_limit"`))
	entry.Fields.Set("status", []byte("429"))
	got := ClassifyIncidentEntry(entry, WorkerPidMap{})
	want := &IncidentEvent{TimeMs: 46, Severity: IncidentSeverityError, Category: IncidentCategoryAnomaly, EventClass: "provider", Subject: "provider", Summary: "provider stream failure"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("event = %#v, want %#v", got, want)
	}
}

func TestIncidentCommandErrorMessageStripsRustErrorPrefixWhitespace(t *testing.T) {
	entry := IncidentLogEntry{
		TimeMs:    48,
		Level:     "warn",
		Component: "coding-agent.daemon-supervisor",
		Msg:       "Supervisor command status failed: Error:\tboom",
	}
	got := ClassifyIncidentEntry(entry, WorkerPidMap{})
	want := &IncidentEvent{
		TimeMs:     48,
		Severity:   IncidentSeverityWarn,
		Category:   IncidentCategorySupervisor,
		EventClass: "command-failure",
		Subject:    "daemon",
		Summary:    "command status failed: boom",
		Tokens:     []string{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("event = %#v, want %#v", got, want)
	}
}

func TestDaemonCommandFailureKeepsWorkerBeforeSessionTokens(t *testing.T) {
	socket := "/tmp/worker-abc-aaaaaaaaaaaa.sock"
	entry := IncidentLogEntry{
		TimeMs:     47,
		Level:      "warn",
		Component:  "coding-agent.daemon",
		Msg:        `daemon command "list_sessions" failed: Error: Unknown active session: session-123`,
		SocketPath: &socket,
	}
	got := ClassifyIncidentEntry(entry, WorkerPidMap{})
	want := &IncidentEvent{
		TimeMs:     47,
		Severity:   IncidentSeverityWarn,
		Category:   IncidentCategorySupervisor,
		EventClass: "command-failure",
		Subject:    "worker aaaaaaaaaaaa",
		Summary:    "command list_sessions failed: unknown active session session-123",
		Tokens:     []string{"aaaaaaaaaaaa", "session-123"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("event = %#v, want %#v", got, want)
	}
}

func TestCrashForwardDuplicateOnlyCrossComponent(t *testing.T) {
	socket := "/tmp/worker-abc-5b1d3aeb91ee.sock"
	pid := int64(15)
	worker := IncidentLogEntry{TimeMs: 100, Level: "warn", Component: "coding-agent.daemon", Msg: "uncaught exception: Error: write EPIPE", SocketPath: &socket, Pid: &pid}
	forward := IncidentLogEntry{TimeMs: 100, Level: "warn", Component: "coding-agent.daemon-supervisor", Msg: "Session worker 5b1d3aeb91ee stderr: uncaught exception: Error: write EPIPE", SocketPath: &socket, Pid: &pid}
	got := CollectIncidentEvents([]IncidentLogEntry{worker, forward}, CollectWorkerPidMap([]IncidentLogEntry{worker, forward}))
	if len(got) != 1 || got[0].EventClass != "worker-crash" || got[0].Severity != IncidentSeverityCritical {
		t.Fatalf("%#v", got)
	}
}
