package core

import (
	"reflect"
	"testing"
)

type telemetryTrackRecord struct {
	name       string
	properties map[string]any
}

func (record *telemetryTrackRecord) Track(name string, properties map[string]any) {
	record.name = name
	record.properties = properties
}

func TestTrackDaemonEventSummaryIncludesUsageMaximumOnlyWhenListed(t *testing.T) {
	record := &telemetryTrackRecord{}
	TrackDaemonEventSummary(record, 12_000, map[string]uint64{
		"worker_exited_count":       3,
		"saved_sessions_list_count": 2,
	}, 7)
	want := map[string]any{
		"kind":                          "summary",
		"window_ms":                     uint64(12_000),
		"worker_exited_count":           uint64(3),
		"saved_sessions_list_count":     uint64(2),
		"saved_sessions_usage_rows_max": uint64(7),
	}
	if record.name != "daemon event" || !reflect.DeepEqual(record.properties, want) {
		t.Fatalf("tracked event = %q %#v, want %q %#v", record.name, record.properties, "daemon event", want)
	}

	TrackDaemonEventSummary(record, 1, map[string]uint64{"worker_started_count": 1}, 7)
	want = map[string]any{"kind": "summary", "window_ms": uint64(1), "worker_started_count": uint64(1)}
	if !reflect.DeepEqual(record.properties, want) {
		t.Fatalf("tracked properties = %#v, want %#v", record.properties, want)
	}
}

func TestTrackCompactionAbortDeclaredUsesDaemonEventSummaryKind(t *testing.T) {
	record := &telemetryTrackRecord{}
	TrackCompactionAbortDeclared(record)
	want := map[string]any{"kind": "compaction_abort_declared", "count": 1}
	if record.name != "daemon event" || !reflect.DeepEqual(record.properties, want) {
		t.Fatalf("tracked event = %q %#v, want %q %#v", record.name, record.properties, "daemon event", want)
	}
}

func TestTrackProviderStatusViewedCountsOnlyExpiredAndError(t *testing.T) {
	record := &telemetryTrackRecord{}
	providers := []ProviderStatus{
		{State: StateExpired},
		{State: StateError},
		{State: StateOK},
	}
	TrackProviderStatusViewed(record, providers, ProviderStatusRefetch)
	want := map[string]any{"provider_count": 3, "error_count": 2, "refresh": true}
	if record.name != "provider status viewed" || !reflect.DeepEqual(record.properties, want) {
		t.Fatalf("tracked event = %q %#v, want %q %#v", record.name, record.properties, "provider status viewed", want)
	}
}

func TestSessionTelemetryNoteBackgroundWakesPaused(t *testing.T) {
	telemetry := &SessionTelemetry{}
	telemetry.NoteBackgroundWakesPaused()
	telemetry.NoteBackgroundWakesPaused()
	telemetry.mu.Lock()
	got := telemetry.State["background_wake_pause_count"]
	telemetry.mu.Unlock()
	if got != uint64(2) {
		t.Fatalf("background_wake_pause_count = %v, want 2", got)
	}
}

func TestSessionTelemetryNoteCompactionAccumulatesCountAndDuration(t *testing.T) {
	telemetry := &SessionTelemetry{}
	duration := uint64(45)
	telemetry.NoteCompaction(&duration)
	telemetry.NoteCompaction(nil)
	telemetry.mu.Lock()
	got := map[string]any{
		"compaction_count":       telemetry.State["compaction_count"],
		"compaction_duration_ms": telemetry.State["compaction_duration_ms"],
	}
	telemetry.mu.Unlock()
	want := map[string]any{"compaction_count": uint64(2), "compaction_duration_ms": uint64(45)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("compaction telemetry = %#v, want %#v", got, want)
	}
}

func TestSessionTelemetryNoteGroupHarnessEntriesCreatedUsesSessionCounters(t *testing.T) {
	counters := &SessionCounters{}
	telemetry := &SessionTelemetry{counters: counters}
	telemetry.NoteGroupHarnessEntriesCreated(3)
	counters.mu.Lock()
	got := counters.values["group_harness_entries_created"]
	counters.mu.Unlock()
	if got != 3 {
		t.Fatalf("group_harness_entries_created = %d, want 3", got)
	}
}

func TestSessionTelemetryNotePromptSegmentEditTracksEvent(t *testing.T) {
	record := &telemetryTrackRecord{}
	telemetry := &SessionTelemetry{trackPromptSegmentEdit: func() {
		record.Track("session prompt segments changed", map[string]any{})
	}}
	telemetry.NotePromptSegmentEdit()
	if record.name != "session prompt segments changed" || len(record.properties) != 0 {
		t.Fatalf("tracked event = %q %#v, want empty prompt-segment event", record.name, record.properties)
	}
}
