package daemon

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

type LedgerRecord struct {
	Op      string
	ChildID string
	Parent  string
	Child   string
	Depth   uint32
	Name    string
	Reason  string
	At      string
	Factory json.RawMessage
	Usage   *SessionUsageSummary
	ByModel []ModelUsageSummary
}
type ReplayLedgerEdge struct {
	ChildID      string
	Parent       string
	Child        string
	Depth        uint32
	Name         string
	Deleted      bool
	DeleteReason string
	Usage        *SessionUsageSummary
	ByModel      []ModelUsageSummary
	Factory      *RlmFactoryTag
}

func ledgerRawString(m map[string]json.RawMessage, key string) (string, bool) {
	var v *string
	if err := json.Unmarshal(m[key], &v); err != nil || v == nil {
		return "", false
	}
	return *v, true
}

// ParseLedgerLine validates the v1 record grammar; unknown operations are ignored.
func ParseLedgerLine(line string, index int) (*LedgerRecord, error) {
	var r map[string]json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &r); err != nil {
		return nil, fmt.Errorf("malformed RLM ledger line %d", index+1)
	}
	var version int
	_ = json.Unmarshal(r["v"], &version)
	if version != 1 {
		return nil, fmt.Errorf("malformed RLM ledger line %d: unsupported record version", index+1)
	}
	at, ok := ledgerRawString(r, "at")
	if !ok {
		return nil, fmt.Errorf("malformed RLM ledger line %d: missing at", index+1)
	}
	op, _ := ledgerRawString(r, "op")
	if op != "spawn" && op != "rename" && op != "delete" {
		return nil, nil
	}
	rec := &LedgerRecord{Op: op, At: at, Factory: r["factory"]}
	var childIDOK, childOK, nameOK, parentOK bool
	rec.ChildID, childIDOK = ledgerRawString(r, "childId")
	rec.Child, childOK = ledgerRawString(r, "child")
	rec.Name, nameOK = ledgerRawString(r, "name")
	rec.Parent, parentOK = ledgerRawString(r, "parent")
	rec.Reason, _ = ledgerRawString(r, "reason")
	if op == "spawn" {
		var depth uint64
		_ = json.Unmarshal(r["depth"], &depth)
		if !childIDOK || !parentOK || !childOK || !nameOK || depth == 0 || depth > uint64(^uint32(0)) {
			return nil, fmt.Errorf("malformed RLM ledger line %d: invalid spawn record", index+1)
		}
		rec.Depth = uint32(depth)
	} else if !childIDOK || !childOK {
		return nil, fmt.Errorf("malformed RLM ledger line %d: invalid %s record", index+1, op)
	}
	if op == "rename" && !nameOK {
		return nil, fmt.Errorf("malformed RLM ledger line %d: invalid rename record", index+1)
	}
	if op == "delete" && rec.Reason != "user" && rec.Reason != "parent-teardown" && rec.Reason != "revoked" && rec.Reason != "gc" {
		return nil, fmt.Errorf("malformed RLM ledger line %d: invalid delete record", index+1)
	}
	if op == "delete" && len(r["usage"]) > 0 {
		var snapshot struct {
			InputTokens   *uint64         `json:"inputTokens"`
			OutputTokens  *uint64         `json:"outputTokens"`
			Cost          *float64        `json:"cost"`
			CostBreakdown json.RawMessage `json:"costBreakdown"`
			ByModel       json.RawMessage `json:"byModel"`
		}
		invalid := fmt.Errorf("malformed RLM ledger line %d: invalid delete usage", index+1)
		if err := json.Unmarshal(r["usage"], &snapshot); err != nil || snapshot.InputTokens == nil || snapshot.OutputTokens == nil || snapshot.Cost == nil || math.IsNaN(*snapshot.Cost) || math.Signbit(*snapshot.Cost) {
			return nil, invalid
		}
		rec.Usage = &SessionUsageSummary{InputTokens: *snapshot.InputTokens, OutputTokens: *snapshot.OutputTokens, Cost: *snapshot.Cost}
		if len(snapshot.CostBreakdown) > 0 {
			var cost struct {
				Input      *float64 `json:"input"`
				Output     *float64 `json:"output"`
				CacheRead  *float64 `json:"cacheRead"`
				CacheWrite *float64 `json:"cacheWrite"`
				Total      *float64 `json:"total"`
			}
			if err := json.Unmarshal(snapshot.CostBreakdown, &cost); err != nil || cost.Input == nil || cost.Output == nil || cost.CacheRead == nil || cost.CacheWrite == nil || cost.Total == nil {
				return nil, invalid
			}
			rec.Usage.CostBreakdown = &UsageCost{Input: *cost.Input, Output: *cost.Output, CacheRead: *cost.CacheRead, CacheWrite: *cost.CacheWrite, Total: *cost.Total}
		}
		rec.ByModel = decodeLedgerModelBreakdown(snapshot.ByModel)
	}
	return rec, nil
}

func decodeLedgerModelBreakdown(data json.RawMessage) []ModelUsageSummary {
	var rows []map[string]json.RawMessage
	if json.Unmarshal(data, &rows) != nil || rows == nil {
		return nil
	}
	models := make([]ModelUsageSummary, len(rows))
	for i, row := range rows {
		m := &models[i]
		for _, field := range []struct {
			name  string
			value any
		}{
			{"provider", &m.Provider}, {"id", &m.ID},
			{"input", &m.Input}, {"output", &m.Output},
			{"cacheRead", &m.CacheRead}, {"cacheWrite", &m.CacheWrite}, {"cost", &m.Cost},
		} {
			raw := row[field.name]
			if string(raw) == "null" || json.Unmarshal(raw, field.value) != nil {
				return nil
			}
		}
	}
	return models
}

// ReplayLedger applies valid records in order; one malformed row is returned as an indexed error.
func ReplayLedger(data []byte) ([]ReplayLedgerEdge, []error) {
	var edges []ReplayLedgerEdge
	indices := map[string]int{}
	var errs []error
	for i, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		rec, err := ParseLedgerLine(line, i)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if rec == nil {
			continue
		}
		key := rec.ChildID + "\x00" + CanonicalSessionPath(rec.Child)
		ix, ok := indices[key]
		if !ok && rec.Op != "spawn" {
			for candidate, edge := range edges {
				if edge.ChildID != rec.ChildID {
					continue
				}
				if ok {
					ix, ok = 0, false
					break
				}
				ix, ok = candidate, true
			}
		}
		if ok {
			if rec.Op == "spawn" {
				var factory *RlmFactoryTag
				if len(rec.Factory) > 0 {
					var tag RlmFactoryTag
					if json.Unmarshal(rec.Factory, &tag) == nil {
						factory = &tag
					}
				}
				edges[ix] = ReplayLedgerEdge{ChildID: rec.ChildID, Parent: rec.Parent, Child: rec.Child, Depth: rec.Depth, Name: rec.Name, Factory: factory}
				continue
			}
			edge := &edges[ix]
			switch rec.Op {
			case "rename":
				edge.Name = rec.Name
			case "delete":
				edge.Deleted = true
				edge.DeleteReason = rec.Reason
				if rec.Usage != nil {
					edge.Usage = rec.Usage
					edge.ByModel = rec.ByModel
				}
			}
			continue
		}
		if rec.Op == "spawn" {
			indices[key] = len(edges)
			var factory *RlmFactoryTag
			if len(rec.Factory) > 0 {
				var tag RlmFactoryTag
				if json.Unmarshal(rec.Factory, &tag) == nil {
					factory = &tag
				}
			}
			edges = append(edges, ReplayLedgerEdge{ChildID: rec.ChildID, Parent: rec.Parent, Child: rec.Child, Depth: rec.Depth, Name: rec.Name, Factory: factory})
		}
	}
	return edges, errs
}
