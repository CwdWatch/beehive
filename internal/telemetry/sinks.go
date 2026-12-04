package telemetry

import (
	"context"
	"encoding/json"
	"os"
	"sync"
)

type NoopSink struct{}

func (NoopSink) Send(context.Context, []TelemetryEvent) (SinkOutcome, error) {
	return SinkOutcome{}, nil
}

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

type FileSink struct {
	Path string
	mu   sync.Mutex
}

func (f *FileSink) Send(_ context.Context, e []TelemetryEvent) (SinkOutcome, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	file, err := os.OpenFile(f.Path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return SinkOutcome{}, err
	}
	defer file.Close()
	enc := json.NewEncoder(file)
	for _, event := range e {
		if err := enc.Encode(event); err != nil {
			return SinkOutcome{}, err
		}
	}
	return SinkOutcome{Delivered: len(e)}, nil
}
