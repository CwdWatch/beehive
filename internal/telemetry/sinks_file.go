package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const DefaultMaxBytes uint64 = 5 * 1024 * 1024
const telemetryFileName = "telemetry.jsonl"

type FileSink struct {
	Path     string
	MaxBytes uint64
	mu       sync.Mutex
}

func NewFileSink(agentDir string) *FileSink {
	return &FileSink{Path: filepath.Join(agentDir, telemetryFileName), MaxBytes: DefaultMaxBytes}
}

func NewFileSinkAt(path string) *FileSink { return &FileSink{Path: path, MaxBytes: DefaultMaxBytes} }

func (f *FileSink) Send(_ context.Context, installID string, events []TelemetryEvent) (SinkOutcome, error) {
	if len(events) == 0 {
		return SinkOutcome{}, nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	capBytes := f.MaxBytes
	if capBytes == 0 {
		capBytes = DefaultMaxBytes
	}
	if info, err := os.Stat(f.Path); err == nil {
		if uint64(info.Size()) >= capBytes {
			rotated := f.Path + ".1"
			if err := os.Rename(f.Path, rotated); err != nil {
				return SinkOutcome{}, fmt.Errorf("rotate %s -> %s: %w", f.Path, rotated, err)
			}
		}
	} else if !os.IsNotExist(err) {
		return SinkOutcome{}, fmt.Errorf("stat %s: %w", f.Path, err)
	}
	file, err := os.OpenFile(f.Path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return SinkOutcome{}, fmt.Errorf("open %s: %w", f.Path, err)
	}
	for _, event := range events {
		value := struct {
			ID         string     `json:"id"`
			Name       string     `json:"name"`
			Timestamp  string     `json:"timestamp"`
			DistinctID string     `json:"distinct_id"`
			Properties Properties `json:"properties"`
		}{event.ID, event.Name, event.TimestampISO8601(), installID, event.Properties}
		if err := json.NewEncoder(file).Encode(value); err != nil {
			file.Close()
			return SinkOutcome{}, err
		}
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return SinkOutcome{}, err
	}
	if err := file.Close(); err != nil {
		return SinkOutcome{}, err
	}
	if err := os.Chmod(f.Path, 0600); err != nil {
		return SinkOutcome{}, fmt.Errorf("chmod 600 %s: %w", f.Path, err)
	}
	return SinkOutcome{Delivered: len(events)}, nil
}
