package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const defaultMaxBytes uint64 = 5 * 1024 * 1024
const telemetryFileName = "telemetry.jsonl"

type FileSink struct {
	path     string
	maxBytes uint64
	mu       sync.Mutex
}

func NewFileSink(agentDir string) *FileSink {
	return &FileSink{path: filepath.Join(agentDir, telemetryFileName), maxBytes: defaultMaxBytes}
}

func (f *FileSink) Send(_ context.Context, installID string, events []TelemetryEvent) (SinkOutcome, error) {
	if len(events) == 0 {
		return SinkOutcome{}, nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	capBytes := f.maxBytes
	if capBytes == 0 {
		capBytes = defaultMaxBytes
	}
	if info, err := os.Stat(f.path); err == nil {
		if uint64(info.Size()) >= capBytes {
			rotated := f.path + ".1"
			if err := os.Rename(f.path, rotated); err != nil {
				return SinkOutcome{}, fmt.Errorf("rotate %s -> %s: %w", f.path, rotated, err)
			}
		}
	} else if !os.IsNotExist(err) {
		return SinkOutcome{}, fmt.Errorf("stat %s: %w", f.path, err)
	}
	file, err := os.OpenFile(f.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return SinkOutcome{}, fmt.Errorf("open %s: %w", f.path, err)
	}
	encoder := json.NewEncoder(file)
	encoder.SetEscapeHTML(false)
	for _, event := range events {
		value := struct {
			ID         string     `json:"id"`
			Name       string     `json:"name"`
			Timestamp  string     `json:"timestamp"`
			Properties Properties `json:"properties"`
			DistinctID string     `json:"distinct_id"`
		}{event.ID, event.Name, event.TimestampISO8601(), event.Properties.object(), installID}
		if err := encoder.Encode(value); err != nil {
			file.Close()
			return SinkOutcome{}, err
		}
	}
	if err := file.Close(); err != nil {
		return SinkOutcome{}, err
	}
	if err := os.Chmod(f.path, 0600); err != nil {
		return SinkOutcome{}, fmt.Errorf("chmod 600 %s: %w", f.path, err)
	}
	return SinkOutcome{Delivered: len(events)}, nil
}
