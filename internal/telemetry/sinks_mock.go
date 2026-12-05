package telemetry

import (
	"context"
	"sync"
)

type RecordedBatch struct {
	InstallID string
	Events    []TelemetryEvent
}

type MockSink struct {
	mu          sync.Mutex
	Batches     []RecordedBatch
	failBatches bool
}

func NewMockSink() *MockSink { return &MockSink{} }

func FailingMockSink() *MockSink { return &MockSink{failBatches: true} }

func (m *MockSink) Send(_ context.Context, installID string, events []TelemetryEvent) (SinkOutcome, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failBatches {
		return SinkOutcome{Dropped: len(events)}, nil
	}
	copyEvents := append([]TelemetryEvent(nil), events...)
	m.Batches = append(m.Batches, RecordedBatch{InstallID: installID, Events: copyEvents})
	return SinkOutcome{Delivered: len(events)}, nil
}

func (m *MockSink) BatchesSnapshot() []RecordedBatch {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]RecordedBatch, len(m.Batches))
	for i, batch := range m.Batches {
		result[i] = RecordedBatch{InstallID: batch.InstallID, Events: append([]TelemetryEvent(nil), batch.Events...)}
	}
	return result
}

func (m *MockSink) Events() []TelemetryEvent {
	var events []TelemetryEvent
	for _, batch := range m.BatchesSnapshot() {
		events = append(events, batch.Events...)
	}
	return events
}

func (m *MockSink) EventNames() []string {
	var names []string
	for _, event := range m.Events() {
		names = append(names, event.Name)
	}
	return names
}

func (m *MockSink) Clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Batches = nil
}
