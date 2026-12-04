package core

import (
	"sync"
	"sync/atomic"
)

const ExecutionModeUnknown = "unknown"

// RecordingSwitch provides a live privacy switch at recording boundaries.
type RecordingSwitch struct{ Enabled func() bool }

// TelemetryWiring carries a client, execution mode, clock and opt-out switch.
type TelemetryWiring struct {
	Client           any
	ExecutionMode    *string
	Now              func() uint64
	TelemetryEnabled *RecordingSwitch
}

// SkillCounts are aggregate skill counts safe for telemetry.
type SkillCounts struct {
	SkillCount       int
	PythonSkillCount int
}

// SessionCounters holds aggregate counters, gated by the live opt-out.
type SessionCounters struct {
	mu      sync.Mutex
	values  map[string]uint64
	enabled func() bool
}

func (c *SessionCounters) Add(name string, n uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.enabled != nil && !c.enabled() {
		return
	}
	if c.values == nil {
		c.values = map[string]uint64{}
	}
	c.values[name] += n
}

// SessionTelemetry owns session-scoped state and idempotent finalization.
type SessionTelemetry struct {
	mu    sync.Mutex
	State map[string]any
	ended atomic.Bool
}

func (s *SessionTelemetry) End() bool { return s != nil && s.ended.CompareAndSwap(false, true) }
