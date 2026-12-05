package telemetry

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type clientTestSink struct {
	outcomes chan []TelemetryEvent
	calls    atomic.Uint64
	fail     bool
}

func (s *clientTestSink) Send(_ context.Context, _ string, events []TelemetryEvent) (SinkOutcome, error) {
	s.calls.Add(1)
	if s.outcomes != nil {
		s.outcomes <- append([]TelemetryEvent(nil), events...)
	}
	if s.fail {
		return SinkOutcome{Dropped: len(events)}, nil
	}
	return SinkOutcome{Delivered: len(events)}, nil
}

func TestTelemetryClientFlushMergesBaseAndShutdownDrains(t *testing.T) {
	mock := &MockSink{}
	config := NewTelemetryClientConfig("install-1")
	config.FlushInterval = time.Hour
	config.BaseProperties = Properties{"version": "1.2.3", "shared": "base"}
	config.Sinks = []TelemetrySink{mock}
	client := NewTelemetryClient(config)
	properties := Properties{"shared": "event", "extra": true}
	client.Track("custom event", properties)
	if err := client.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(mock.Batches()) != 1 || len(mock.Batches()[0].Events) != 1 {
		t.Fatalf("unexpected flush batches: %#v", mock.Batches())
	}
	event := mock.Batches()[0].Events[0]
	if event.Properties["version"] != "1.2.3" || event.Properties["shared"] != "event" || event.Properties["extra"] != true {
		t.Fatalf("base/event property merge mismatch: %#v", event.Properties)
	}
	client.Track("last event", NewProperties())
	if err := client.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(mock.Batches()) != 2 || mock.Batches()[1].Events[0].Name != "last event" {
		t.Fatalf("shutdown did not drain: %#v", mock.Batches())
	}
	client.Track("after shutdown", NewProperties())
	if got := client.DroppedCount(); got != 1 {
		t.Fatalf("post-shutdown drop count = %d, want 1", got)
	}
}

func TestTelemetryClientQueueDropsOldestPerSink(t *testing.T) {
	mock := &MockSink{}
	config := NewTelemetryClientConfig("install-1")
	config.BatchSize = 100
	config.QueueCapacity = 4
	config.FlushInterval = time.Hour
	config.Sinks = []TelemetrySink{mock}
	client := NewTelemetryClient(config)
	for i := 0; i < 10; i++ {
		client.Track("event", Properties{"index": i})
	}
	if err := client.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := client.DroppedCount(); got != 6 {
		t.Fatalf("dropped count = %d, want 6", got)
	}
	if len(mock.Batches()) != 1 || len(mock.Batches()[0].Events) != 4 {
		t.Fatalf("unexpected retained batch: %#v", mock.Batches())
	}
	for i, event := range mock.Batches()[0].Events {
		if got := event.Properties["index"]; got != i+6 {
			t.Errorf("event %d retained index %v, want %d", i, got, i+6)
		}
	}
	if err := client.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestTelemetryClientDisabledSwitchDropsAndResumes(t *testing.T) {
	var enabled atomic.Bool
	sink := &MockSink{}
	config := NewTelemetryClientConfig("install-1")
	config.FlushInterval = time.Hour
	config.Enabled = enabled.Load
	config.Sinks = []TelemetrySink{sink}
	client := NewTelemetryClient(config)
	client.Track("while disabled", NewProperties())
	if err := client.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := client.DroppedCount(); got != 1 {
		t.Fatalf("disabled drop count = %d, want 1", got)
	}
	enabled.Store(true)
	client.Track("enabled", NewProperties())
	if err := client.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sink.Batches()) != 1 || len(sink.Batches()[0].Events) != 1 || sink.Batches()[0].Events[0].Name != "enabled" {
		t.Fatalf("live enable did not resume delivery: %#v", sink.Batches())
	}
	if err := client.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestTelemetryClientRetriesExpireAtAttemptLimit(t *testing.T) {
	sink := &clientTestSink{fail: true}
	config := NewTelemetryClientConfig("install-1")
	config.BatchSize = 1
	config.FlushInterval = time.Hour
	config.Retry.MaxAttempts = 1
	config.Sinks = []TelemetrySink{sink}
	client := NewTelemetryClient(config)
	client.Track("fails", NewProperties())
	if err := client.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := sink.calls.Load(); got != 1 {
		t.Fatalf("send calls = %d, want 1", got)
	}
	if got := client.DroppedCount(); got != 1 {
		t.Fatalf("expired drop count = %d, want 1", got)
	}
	if err := client.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestTelemetryClientZeroRetryAttemptsDropBeforeSending(t *testing.T) {
	sink := &clientTestSink{fail: true}
	config := NewTelemetryClientConfig("install-1")
	config.BatchSize = 1
	config.FlushInterval = time.Hour
	config.Retry.MaxAttempts = 0
	config.Sinks = []TelemetrySink{sink}
	client := NewTelemetryClient(config)
	client.Track("expires immediately", NewProperties())
	if err := client.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := sink.calls.Load(); got != 0 {
		t.Fatalf("send calls = %d, want no attempts", got)
	}
	if got := client.DroppedCount(); got != 1 {
		t.Fatalf("expired drop count = %d, want 1", got)
	}
	if err := client.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestTelemetryClientIntervalFlushesWithoutBatchFill(t *testing.T) {
	sink := &clientTestSink{outcomes: make(chan []TelemetryEvent, 1)}
	config := NewTelemetryClientConfig("install-1")
	config.FlushInterval = 10 * time.Millisecond
	config.Sinks = []TelemetrySink{sink}
	client := NewTelemetryClient(config)
	client.Track("interval", NewProperties())
	select {
	case events := <-sink.outcomes:
		if len(events) != 1 || events[0].Name != "interval" {
			t.Fatalf("unexpected interval batch: %#v", events)
		}
	case <-time.After(time.Second):
		t.Fatal("worker did not flush on interval")
	}
	if err := client.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}
