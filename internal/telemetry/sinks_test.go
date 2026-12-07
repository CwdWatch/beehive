package telemetry

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestFileSinkZeroEventPropertiesSerializeAsObject(t *testing.T) {
	sink := NewFileSink(t.TempDir())
	if _, err := sink.Send(context.Background(), "install-1", []TelemetryEvent{{Name: "test"}}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(sink.path)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Properties json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if string(decoded.Properties) != "{}" {
		t.Fatalf("properties = %s, want {}", decoded.Properties)
	}
}

func TestFileSinkWritesDistinctIDAndRotatesPrivately(t *testing.T) {
	dir := t.TempDir()
	sink := NewFileSink(dir)
	sink.maxBytes = 1
	event := NewEvent("started", NewProperties())
	if outcome, err := sink.Send(context.Background(), "install-1", []TelemetryEvent{event}); err != nil || outcome.Delivered != 1 {
		t.Fatalf("send: %#v %v", outcome, err)
	}
	data, err := os.ReadFile(sink.path)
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
	if err := os.Chmod(sink.path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := sink.Send(context.Background(), "install-1", []TelemetryEvent{event}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "telemetry.jsonl.1")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(sink.path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
}

func TestNoopSinkConsumesBatch(t *testing.T) {
	events := []TelemetryEvent{NewEvent("one", NewProperties()), NewEvent("two", NewProperties())}
	outcome, err := (NoopSink{}).Send(context.Background(), "id", events)
	if err != nil || outcome != (SinkOutcome{Delivered: len(events)}) {
		t.Fatalf("send: %#v %v", outcome, err)
	}
}

func TestMockSinkRecordsIdentityAndSupportsFailureAndReset(t *testing.T) {
	sink := NewMockSink()
	events := []TelemetryEvent{NewEvent("one", NewProperties())}
	outcome, err := sink.Send(context.Background(), "id", events)
	if err != nil || outcome.Delivered != 1 {
		t.Fatalf("send: %#v %v", outcome, err)
	}
	if got := sink.Batches(); len(got) != 1 || got[0].InstallID != "id" || !reflect.DeepEqual(got[0].Events, events) {
		t.Fatalf("batches: %#v", got)
	}
	sink.Clear()
	if len(sink.Events()) != 0 {
		t.Fatal("clear left events")
	}
	failing := FailingMockSink()
	outcome, err = failing.Send(context.Background(), "id", events)
	if err != nil || outcome.Dropped != 1 || len(failing.Batches()) != 0 {
		t.Fatalf("failure: %#v %v", outcome, err)
	}
}

func TestMockSinkBatchesAreDeepSnapshots(t *testing.T) {
	sink := NewMockSink()
	events := []TelemetryEvent{NewEvent("one", Properties{"value": "original"})}
	if _, err := sink.Send(context.Background(), "id", events); err != nil {
		t.Fatal(err)
	}
	events[0].Properties["value"] = "caller mutation"
	batches := sink.Batches()
	batches[0].Events[0].Properties["value"] = "snapshot mutation"
	if got := sink.Batches()[0].Events[0].Properties["value"]; got != "original" {
		t.Fatalf("stored event changed through caller or snapshot alias: %v", got)
	}
}
