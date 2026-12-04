package daemon

import (
	"encoding/json"
	"math"
)

type UsageCost struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cacheRead"`
	CacheWrite float64 `json:"cacheWrite"`
	Total      float64 `json:"total"`
}
type Usage struct {
	Input, Output, CacheRead, CacheWrite, TotalTokens uint64
	Cost                                              UsageCost
}
type SessionUsageSummary struct {
	InputTokens   uint64     `json:"inputTokens"`
	OutputTokens  uint64     `json:"outputTokens"`
	Cost          float64    `json:"cost"`
	CostBreakdown *UsageCost `json:"costBreakdown,omitempty"`
}

func SessionUsageSummaryFrom(usage Usage) *SessionUsageSummary {
	input := usage.Input
	input = saturatingAdd(input, usage.CacheRead)
	input = saturatingAdd(input, usage.CacheWrite)
	if input == 0 && usage.Output == 0 && usage.Cost.Total == 0 {
		return nil
	}
	cost := usage.Cost
	return &SessionUsageSummary{InputTokens: input, OutputTokens: usage.Output, Cost: cost.Total, CostBreakdown: &cost}
}
func saturatingAdd(a, b uint64) uint64 {
	if math.MaxUint64-a < b {
		return math.MaxUint64
	}
	return a + b
}

type UsageScan struct {
	entries []usageEntry
	index   map[string]int
}
type usageEntry struct {
	ID    string `json:"id"`
	Usage Usage  `json:"usage"`
}

func (s *UsageScan) Set(id string, usage Usage) {
	if s.index == nil {
		s.index = make(map[string]int)
	}
	if i, ok := s.index[id]; ok {
		s.entries[i].Usage = usage
		return
	}
	s.index[id] = len(s.entries)
	s.entries = append(s.entries, usageEntry{ID: id, Usage: usage})
}
func (s UsageScan) MarshalJSON() ([]byte, error) { return json.Marshal(s.entries) }
func (s *UsageScan) UnmarshalJSON(data []byte) error {
	var entries []usageEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return err
	}
	s.entries = nil
	s.index = make(map[string]int)
	for _, e := range entries {
		s.Set(e.ID, e.Usage)
	}
	return nil
}
func (s UsageScan) RetainedEntries() int { return len(s.entries) }
