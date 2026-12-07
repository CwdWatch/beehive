package telemetry

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
)

type TelemetryEvent struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	TimestampMS uint64     `json:"timestamp_ms"`
	Properties  Properties `json:"properties"`
}

func NewEvent(name string, p Properties) TelemetryEvent {
	if p == nil {
		p = NewProperties()
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	s := hex.EncodeToString(b)
	id := s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:]
	return TelemetryEvent{ID: id, Name: name, TimestampMS: uint64(Now()), Properties: p}
}
func (e TelemetryEvent) TimestampISO8601() string { return EpochMs(e.TimestampMS).ISO8601() }
func (e TelemetryEvent) MarshalJSON() ([]byte, error) {
	type alias TelemetryEvent
	e.Properties = e.Properties.object()
	return json.Marshal(alias(e))
}
