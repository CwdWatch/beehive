package daemon

import "encoding/json"

// WorkerRosterDelta is a worker's ordered roster mutation frame. A missing sequence
// represents a legacy unsequenced update; zero is a real sequence value.
type WorkerRosterDelta struct {
	WorkerToken      string          `json:"workerToken"`
	Summary          json.RawMessage `json:"summary"`
	Removed          []string        `json:"removed"`
	Sequence         *uint64         `json:"sequence"`
	WorkerInstanceID *string         `json:"workerInstanceId"`
}
