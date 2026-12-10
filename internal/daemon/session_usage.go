package daemon

import (
	"context"
	"encoding/json"
	"math"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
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

type sessionUsageJSON struct {
	InputTokens   uint64                `json:"inputTokens"`
	OutputTokens  uint64                `json:"outputTokens"`
	Cost          json.RawMessage       `json:"cost"`
	CostBreakdown *sessionUsageCostJSON `json:"costBreakdown,omitempty"`
}

type sessionUsageCostNumber float64

func (n sessionUsageCostNumber) MarshalJSON() ([]byte, error) {
	value := float64(n)
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return []byte("null"), nil
	}
	if math.Trunc(value) == value && math.Abs(value) < 9_007_199_254_740_992 {
		return json.Marshal(int64(value))
	}
	return []byte(types.FormatSerdeJSONFloat(value)), nil
}

type sessionUsageCostJSON struct {
	Input      sessionUsageCostNumber `json:"input"`
	Output     sessionUsageCostNumber `json:"output"`
	CacheRead  sessionUsageCostNumber `json:"cacheRead"`
	CacheWrite sessionUsageCostNumber `json:"cacheWrite"`
	Total      sessionUsageCostNumber `json:"total"`
}

func (s SessionUsageSummary) jsonFields() sessionUsageJSON {
	cost := json.RawMessage("null")
	if !math.IsNaN(s.Cost) && !math.IsInf(s.Cost, 0) {
		cost = json.RawMessage(types.FormatSerdeJSONFloat(s.Cost))
	}
	var breakdown *sessionUsageCostJSON
	if c := s.CostBreakdown; c != nil {
		breakdown = &sessionUsageCostJSON{sessionUsageCostNumber(c.Input), sessionUsageCostNumber(c.Output), sessionUsageCostNumber(c.CacheRead), sessionUsageCostNumber(c.CacheWrite), sessionUsageCostNumber(c.Total)}
	}
	return sessionUsageJSON{s.InputTokens, s.OutputTokens, cost, breakdown}
}

func (s SessionUsageSummary) MarshalJSON() ([]byte, error) {
	return json.Marshal(s.jsonFields())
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
	messageTotal  Usage
	entries       []usageEntry
	index         map[string]int
	attributed    Usage
	attributedIDs map[string]struct{}
	billed        Usage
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
		s.messageTotal = Usage{}
		for _, entry := range s.entries {
			addSessionUsage(&s.messageTotal, entry.Usage)
		}
		return
	}
	s.index[id] = len(s.entries)
	s.entries = append(s.entries, usageEntry{ID: id, Usage: usage})
	addSessionUsage(&s.messageTotal, usage)
}
func (s UsageScan) MarshalJSON() ([]byte, error) { return json.Marshal(s.entries) }
func (s *UsageScan) UnmarshalJSON(data []byte) error {
	var entries []usageEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return err
	}
	s.entries = nil
	s.index = make(map[string]int)
	s.messageTotal = Usage{}
	for _, e := range entries {
		s.Set(e.ID, e.Usage)
	}
	return nil
}
func (s UsageScan) RetainedEntries() int { return len(s.entries) }

// Usage folds preserve assistant insertion order because floating-point sums are order-sensitive.
type SessionUsageTotals struct{ Own, Total Usage }
type billedRow struct{ usage Usage }
type scanEntry struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Message struct {
		Role  *string         `json:"role"`
		Usage json.RawMessage `json:"usage"`
	} `json:"message"`
	TargetID       *string         `json:"targetId"`
	ChildUsage     json.RawMessage `json:"childUsage"`
	AggregateUsage json.RawMessage `json:"aggregateUsage"`
}

func (s UsageScan) len() int { return len(s.entries) }
func (s *UsageScan) foldMessage(id string, role *string, usage *Usage) {
	if role != nil && *role == "assistant" && usage != nil {
		s.Set(id, *usage)
	}
}
func (s *UsageScan) foldChildAttribution(rowID string, targetID *string, child, aggregate *Usage) {
	if targetID == nil || child == nil || aggregate == nil {
		return
	}
	if _, ok := s.index[*targetID]; !ok {
		return
	}
	s.Set(*targetID, *aggregate)
	if rowID == "" {
		addSessionUsage(&s.attributed, *child)
		return
	}
	if s.attributedIDs == nil {
		s.attributedIDs = make(map[string]struct{})
	}
	if _, ok := s.attributedIDs[rowID]; !ok {
		s.attributedIDs[rowID] = struct{}{}
		addSessionUsage(&s.attributed, *child)
	}
}
func (s *UsageScan) foldBilledRow(row *billedRow) {
	if row != nil {
		addSessionUsage(&s.billed, row.usage)
	}
}
func (s UsageScan) totals() SessionUsageTotals {
	total := s.messageTotal
	addSessionUsage(&total, s.billed)
	own := total
	subtractSessionUsage(&own, s.attributed)
	return SessionUsageTotals{own, total}
}
func (e scanEntry) foldInto(s *UsageScan, billed *billedRow) {
	switch e.Type {
	case "message":
		var u *Usage
		if len(e.Message.Usage) > 0 && string(e.Message.Usage) != "null" {
			var parsed core.ScanUsage
			if json.Unmarshal(e.Message.Usage, &parsed) == nil {
				usage := scanCoreUsage(parsed)
				u = &usage
			}
		}
		s.foldMessage(e.ID, e.Message.Role, u)
	case "child_usage_attributed":
		var child, aggregate *Usage
		if len(e.ChildUsage) > 0 && string(e.ChildUsage) != "null" {
			var parsed core.ScanUsage
			if json.Unmarshal(e.ChildUsage, &parsed) == nil {
				u := scanCoreUsage(parsed)
				child = &u
			}
		}
		if len(e.AggregateUsage) > 0 && string(e.AggregateUsage) != "null" {
			var parsed core.ScanUsage
			if json.Unmarshal(e.AggregateUsage, &parsed) == nil {
				u := scanCoreUsage(parsed)
				aggregate = &u
			}
		}
		s.foldChildAttribution(e.ID, e.TargetID, child, aggregate)
	default:
		s.foldBilledRow(billed)
	}
}
func scanCoreUsage(u core.ScanUsage) Usage {
	return Usage{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite,
		TotalTokens: u.TotalTokens, Cost: UsageCost{Input: float64(u.Cost.Input), Output: float64(u.Cost.Output),
			CacheRead: float64(u.Cost.CacheRead), CacheWrite: float64(u.Cost.CacheWrite), Total: float64(u.Cost.Total)}}
}

func billedCoreUsage(row *core.BilledRow) Usage {
	u := row.Usage
	return Usage{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite,
		TotalTokens: u.TotalTokens, Cost: UsageCost{Input: float64(u.Cost.Input), Output: float64(u.Cost.Output),
			CacheRead: float64(u.Cost.CacheRead), CacheWrite: float64(u.Cost.CacheWrite), Total: float64(u.Cost.Total)}}
}

func scanFile(path string) (*UsageScan, error) {
	store, err := core.DefaultTranscripts()
	if err != nil {
		return nil, err
	}
	id := core.SessionIDFromRef(path)
	if _, err := store.Header(context.Background(), id); err != nil {
		return nil, err
	}
	lines, _, err := store.Lines(context.Background(), id, 0)
	if err != nil {
		return nil, err
	}
	scan := &UsageScan{}
	for _, line := range lines {
		var e scanEntry
		if json.Unmarshal([]byte(line), &e) == nil {
			var billed *billedRow
			if row := core.BilledLine(e.Type, line); row != nil {
				billed = &billedRow{billedCoreUsage(row)}
			}
			e.foldInto(scan, billed)
		}
	}
	return scan, nil
}

func readOwnUsageSummary(path string) *SessionUsageSummary {
	s, err := scanFile(path)
	if err != nil {
		return nil
	}
	return SessionUsageSummaryFrom(s.totals().Own)
}
func readSessionUsage(path string) *SessionUsageTotals {
	s, err := scanFile(path)
	if err != nil {
		return nil
	}
	t := s.totals()
	return &t
}
func (s *UsageScan) foldStoreEntry(entryType, id string, fields any) {
	raw, _ := json.Marshal(fields)
	var e scanEntry
	if json.Unmarshal(raw, &e) != nil {
		return
	}
	e.Type, e.ID = entryType, id
	var billed *billedRow
	if row := core.BilledLine(entryType, string(raw)); row != nil {
		billed = &billedRow{billedCoreUsage(row)}
	}
	e.foldInto(s, billed)
}

func ownUsageSummaryOf(entries []SessionEntry) *SessionUsageSummary {
	scan := &UsageScan{}
	for _, entry := range entries {
		scan.foldStoreEntry(entry.Type, entry.ID, entry.Fields)
	}
	return SessionUsageSummaryFrom(scan.totals().Own)
}
