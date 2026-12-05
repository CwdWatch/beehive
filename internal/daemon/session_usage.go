package daemon

import (
	"bufio"
	"bytes"
	"encoding/json"
	"math"
	"os"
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
	i, ok := s.index[*targetID]
	if !ok {
		return
	}
	s.entries[i].Usage = *aggregate
	if rowID == "" || s.attributedIDs == nil {
		if s.attributedIDs == nil {
			s.attributedIDs = map[string]struct{}{}
		}
		addSessionUsage(&s.attributed, *child)
		return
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
	var total Usage
	for _, e := range s.entries {
		addSessionUsage(&total, e.Usage)
	}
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
			var parsed Usage
			if json.Unmarshal(e.Message.Usage, &parsed) == nil {
				u = &parsed
			}
		}
		s.foldMessage(e.ID, e.Message.Role, u)
	case "child_usage_attributed":
		var child, aggregate *Usage
		if len(e.ChildUsage) > 0 && string(e.ChildUsage) != "null" {
			var u Usage
			if json.Unmarshal(e.ChildUsage, &u) == nil {
				child = &u
			}
		}
		if len(e.AggregateUsage) > 0 && string(e.AggregateUsage) != "null" {
			var u Usage
			if json.Unmarshal(e.AggregateUsage, &u) == nil {
				aggregate = &u
			}
		}
		s.foldChildAttribution(e.ID, e.TargetID, child, aggregate)
	default:
		s.foldBilledRow(billed)
	}
}
func billedStoreRow(e SessionEntry) *billedRow {
	u, _, ok := billedUsageRow(e)
	if !ok && e.Type != "compaction" {
		return nil
	}
	if e.Type == "compaction" {
		raw, _ := json.Marshal(e.Fields["usage"])
		if len(raw) == 0 || string(raw) == "null" {
			return nil
		}
		_ = json.Unmarshal(raw, &u)
		return &billedRow{u}
	}
	return &billedRow{u}
}
func billedLine(t string, fields map[string]json.RawMessage) *billedRow {
	if t != "compaction" && t != "branch_summary" && t != "custom" {
		return nil
	}
	var e SessionEntry
	e.Type = t
	e.Fields = map[string]any{}
	for k, v := range fields {
		var x any
		_ = json.Unmarshal(v, &x)
		e.Fields[k] = x
	}
	if t == "custom" {
		if usageRawString(fields["customType"]) != "model_usage" {
			return nil
		}
		var d map[string]json.RawMessage
		_ = json.Unmarshal(fields["data"], &d)
		var u Usage
		if json.Unmarshal(d["usage"], &u) != nil {
			return nil
		}
		var p, m string
		_ = json.Unmarshal(d["provider"], &p)
		_ = json.Unmarshal(d["modelId"], &m)
		if p == "" || m == "" {
			return nil
		}
		return &billedRow{u}
	}
	raw := fields["usage"]
	var u Usage
	if len(raw) == 0 || json.Unmarshal(raw, &u) != nil {
		return nil
	}
	return &billedRow{u}
}
func scanFile(path string) (*UsageScan, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s := &UsageScan{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 4096), 16*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var raw map[string]json.RawMessage
		if json.Unmarshal(line, &raw) != nil {
			continue
		}
		var e scanEntry
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		e.foldInto(s, billedLine(e.Type, raw))
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return s, nil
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
func ownUsageSummaryOf(entries []SessionEntry) *SessionUsageSummary {
	s := &UsageScan{}
	for _, entry := range entries {
		raw, _ := json.Marshal(entry.Fields)
		var e scanEntry
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		e.Type = entry.Type
		e.ID = entry.ID
		obj := map[string]json.RawMessage{}
		for k, v := range entry.Fields {
			b, _ := json.Marshal(v)
			obj[k] = b
		}
		e.foldInto(s, billedStoreRow(entry))
	}
	return SessionUsageSummaryFrom(s.totals().Own)
}
