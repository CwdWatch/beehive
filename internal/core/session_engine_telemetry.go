package core

import (
	"math"
	"sync"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/types"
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
	mu                     sync.Mutex
	State                  map[string]any
	RlmChildUsage          RlmChildUsageCounters
	counters               *SessionCounters
	trackPromptSegmentEdit func()
	ended                  atomic.Bool
}

type RlmChildUsageCounters struct {
	Count      uint64
	Input      uint64
	Output     uint64
	CacheRead  uint64
	CacheWrite uint64
	Cost       float64
}

func (s *SessionTelemetry) NoteChildUsageAttributed(usage types.Usage) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.RlmChildUsage.Count = saturatingAdd(s.RlmChildUsage.Count, 1)
	s.RlmChildUsage.Input = saturatingAdd(s.RlmChildUsage.Input, usage.Input)
	s.RlmChildUsage.Output = saturatingAdd(s.RlmChildUsage.Output, usage.Output)
	s.RlmChildUsage.CacheRead = saturatingAdd(s.RlmChildUsage.CacheRead, usage.CacheRead)
	s.RlmChildUsage.CacheWrite = saturatingAdd(s.RlmChildUsage.CacheWrite, usage.CacheWrite)
	cost := float64(usage.Cost.Total)
	if cost > 0 && !math.IsInf(cost, 0) && !math.IsNaN(cost) {
		s.RlmChildUsage.Cost += cost
	}
	s.mu.Unlock()
}

func (s *SessionTelemetry) NoteGroupHarnessEntriesCreated(count uint64) {
	if s == nil || s.counters == nil {
		return
	}
	s.counters.Add("group_harness_entries_created", count)
}

func (s *SessionTelemetry) NotePromptSegmentEdit() {
	if s != nil && s.trackPromptSegmentEdit != nil {
		s.trackPromptSegmentEdit()
	}
}

func (s *SessionTelemetry) End() bool { return s != nil && s.ended.CompareAndSwap(false, true) }

func (s *SessionTelemetry) NoteBackgroundWakesPaused() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.State == nil {
		s.State = make(map[string]any)
	}
	count, _ := s.State["background_wake_pause_count"].(uint64)
	if count < ^uint64(0) {
		count++
	}
	s.State["background_wake_pause_count"] = count
}

// NoteCompaction records completed compactions and their aggregate duration.
// A nil duration contributes a count but no elapsed milliseconds.
func (s *SessionTelemetry) NoteCompaction(durationMS *uint64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.State == nil {
		s.State = make(map[string]any)
	}
	count, _ := s.State["compaction_count"].(uint64)
	s.State["compaction_count"] = saturatingAdd(count, 1)
	duration, _ := s.State["compaction_duration_ms"].(uint64)
	if durationMS != nil {
		duration = saturatingAdd(duration, *durationMS)
	}
	s.State["compaction_duration_ms"] = duration
}
