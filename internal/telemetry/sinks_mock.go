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
	batches     []RecordedBatch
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
	copyEvents := make([]TelemetryEvent, len(events))
	for i := range events {
		copyEvents[i] = cloneEvent(events[i])
	}
	m.batches = append(m.batches, RecordedBatch{InstallID: installID, Events: copyEvents})
	return SinkOutcome{Delivered: len(events)}, nil
}

func (m *MockSink) Batches() []RecordedBatch {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]RecordedBatch, len(m.batches))
	for i, batch := range m.batches {
		result[i] = RecordedBatch{InstallID: batch.InstallID, Events: make([]TelemetryEvent, len(batch.Events))}
		for j := range batch.Events {
			result[i].Events[j] = cloneEvent(batch.Events[j])
		}
	}
	return result
}

func (m *MockSink) Events() []TelemetryEvent {
	var events []TelemetryEvent
	for _, batch := range m.Batches() {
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
	m.batches = nil
}
