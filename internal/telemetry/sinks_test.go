package telemetry

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestFileSinkWritesDistinctIDAndRotatesPrivately(t *testing.T) {
	dir := t.TempDir()
	sink := NewFileSink(dir)
	sink.MaxBytes = 1
	event := NewEvent("started", NewProperties())
	if outcome, err := sink.Send(context.Background(), "install-1", []TelemetryEvent{event}); err != nil || outcome.Delivered != 1 {
		t.Fatalf("send: %#v %v", outcome, err)
	}
	data, err := os.ReadFile(sink.Path)
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	if err := json.Unmarshal(data[:len(data)-1], &row); err != nil {
		t.Fatal(err)
	}
	if row["distinct_id"] != "install-1" || row["timestamp"] != event.TimestampISO8601() {
		t.Fatalf("unexpected row: %#v", row)
	}
	if err := os.Chmod(sink.Path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := sink.Send(context.Background(), "install-1", []TelemetryEvent{event}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "telemetry.jsonl.1")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(sink.Path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
}

func TestMockSinkRecordsIdentityAndSupportsFailureAndReset(t *testing.T) {
	sink := NewMockSink()
	events := []TelemetryEvent{NewEvent("one", NewProperties())}
	outcome, err := sink.Send(context.Background(), "id", events)
	if err != nil || outcome.Delivered != 1 {
		t.Fatalf("send: %#v %v", outcome, err)
	}
	if got := sink.BatchesSnapshot(); len(got) != 1 || got[0].InstallID != "id" || !reflect.DeepEqual(got[0].Events, events) {
		t.Fatalf("batches: %#v", got)
	}
	sink.Clear()
	if len(sink.Events()) != 0 {
		t.Fatal("clear left events")
	}
	failing := FailingMockSink()
	outcome, err = failing.Send(context.Background(), "id", events)
	if err != nil || outcome.Dropped != 1 || len(failing.BatchesSnapshot()) != 0 {
		t.Fatalf("failure: %#v %v", outcome, err)
	}
}
