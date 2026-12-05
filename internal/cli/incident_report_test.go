package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func reportEntry(t *testing.T, timestamp, message string) IncidentLogEntry {
	t.Helper()
	line, err := json.Marshal(map[string]any{"ts": timestamp, "level": "warn", "component": "coding-agent.daemon-supervisor", "msg": message})
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := parseIncidentJSONLine(string(line))
	if !ok {
		t.Fatalf("failed to parse fixture: %s", line)
	}
	return entry
}

func TestBuildIncidentReportClassifiesAndAggregates(t *testing.T) {
	entries := []IncidentLogEntry{
		reportEntry(t, "2026-09-10T20:00:05.000Z", "Beehive daemon supervisor e14de15c listening on /tmp/beehive-501/daemon.sock"),
		reportEntry(t, "2026-09-10T20:00:06.000Z", "Beehive daemon supervisor e14de15c listening on /tmp/beehive-501/daemon.sock"),
	}
	window := IncidentReportOptions{SinceMS: time.Date(2026, time.September, 10, 20, 0, 0, 0, time.UTC).UnixMilli(), UntilMS: time.Date(2026, time.September, 10, 20, 30, 0, 0, time.UTC).UnixMilli()}
	got := BuildIncidentReport(entries, window)
	if !strings.Contains(got, "Beehive incident timeline") || !strings.Contains(got, "Window: 09-10 20:00:00 → 09-10 20:30:00 UTC (30m)") {
		t.Fatalf("missing report header: %s", got)
	}
	if !strings.Contains(got, "daemon supervisor listening (x2, until 09-10 20:00:06)") {
		t.Fatalf("events were not classified and aggregated: %s", got)
	}
	if !strings.Contains(got, "Session anomalies\n  (none)") || !strings.Contains(got, "Recovery\n  (none)") {
		t.Fatalf("empty report sections are missing: %s", got)
	}
}

func TestBuildIncidentReportSessionFilterAndSourceCounts(t *testing.T) {
	entry := reportEntry(t, "2026-09-10T20:05:00.000Z", `Supervisor command set_session_name failed: Error: Agent name "Faerie" is unavailable`)
	source, scanned, skipped := "agent.jsonl", 8, 2
	options := IncidentReportOptions{SinceMS: time.Date(2026, time.September, 10, 20, 0, 0, 0, time.UTC).UnixMilli(), UntilMS: time.Date(2026, time.September, 10, 20, 30, 0, 0, time.UTC).UnixMilli(), Session: "Faerie", Source: &source, ScannedCount: &scanned, SkippedCount: &skipped}
	got := BuildIncidentReport([]IncidentLogEntry{entry}, options)
	if !strings.Contains(got, "Source: agent.jsonl (8 lines scanned, 1 events in window, 2 unreadable skipped)") || !strings.Contains(got, "Session filter: Faerie") || !strings.Contains(got, `Agent name "Faerie" is unavailable`) {
		t.Fatalf("session-filtered report incomplete: %s", got)
	}
	options.Session = "not-a-session"
	got = BuildIncidentReport([]IncidentLogEntry{entry}, options)
	if !strings.Contains(got, `reference session "not-a-session"`) {
		t.Fatalf("missing unmatched-session explanation: %s", got)
	}
}
