package telemetry

import (
	"context"
	"encoding/json"
	"os"
	"sync"
)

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
