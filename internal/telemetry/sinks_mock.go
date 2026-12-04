package telemetry

import (
	"context"
	"sync"
)

type RecordedBatch struct{ Events []TelemetryEvent }
type MockSink struct {
	mu      sync.Mutex
	Batches []RecordedBatch
}

func (m *MockSink) Send(_ context.Context, e []TelemetryEvent) (SinkOutcome, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Batches = append(m.Batches, RecordedBatch{append([]TelemetryEvent(nil), e...)})
	return SinkOutcome{Delivered: len(e)}, nil
}
