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
	Usage   json.RawMessage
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
	var v string
	err := json.Unmarshal(m[key], &v)
	return v, err == nil && v != ""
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
	rec := &LedgerRecord{Op: op, At: at, Factory: r["factory"], Usage: r["usage"]}
	rec.ChildID, _ = ledgerRawString(r, "childId")
	rec.Child, _ = ledgerRawString(r, "child")
	rec.Name, _ = ledgerRawString(r, "name")
	rec.Parent, _ = ledgerRawString(r, "parent")
	rec.Reason, _ = ledgerRawString(r, "reason")
	if op == "spawn" {
		var depth uint64
		_ = json.Unmarshal(r["depth"], &depth)
		if rec.ChildID == "" || rec.Parent == "" || rec.Child == "" || rec.Name == "" || depth == 0 || depth > uint64(^uint32(0)) {
			return nil, fmt.Errorf("malformed RLM ledger line %d: invalid spawn record", index+1)
		}
		rec.Depth = uint32(depth)
	} else if rec.ChildID == "" || rec.Child == "" {
		return nil, fmt.Errorf("malformed RLM ledger line %d: invalid %s record", index+1, op)
	}
	if op == "rename" && rec.Name == "" {
		return nil, fmt.Errorf("malformed RLM ledger line %d: invalid rename record", index+1)
	}
	if op == "delete" && rec.Reason != "user" && rec.Reason != "parent-teardown" && rec.Reason != "revoked" && rec.Reason != "gc" {
		return nil, fmt.Errorf("malformed RLM ledger line %d: invalid delete record", index+1)
	}
	if op == "delete" && len(rec.Usage) > 0 {
		var snapshot struct {
			Summary       *SessionUsageSummary `json:"summary"`
			InputTokens   *uint64              `json:"inputTokens"`
			OutputTokens  *uint64              `json:"outputTokens"`
			Cost          *float64             `json:"cost"`
			CostBreakdown *UsageCost           `json:"costBreakdown"`
		}
		if err := json.Unmarshal(rec.Usage, &snapshot); err != nil {
			return nil, fmt.Errorf("malformed RLM ledger line %d: invalid delete usage", index+1)
		}
		if snapshot.Summary != nil {
			snapshot.InputTokens = &snapshot.Summary.InputTokens
			snapshot.OutputTokens = &snapshot.Summary.OutputTokens
			snapshot.Cost = &snapshot.Summary.Cost
		}
		if snapshot.InputTokens == nil || snapshot.OutputTokens == nil || snapshot.Cost == nil || math.IsNaN(*snapshot.Cost) || math.Signbit(*snapshot.Cost) {
			return nil, fmt.Errorf("malformed RLM ledger line %d: invalid delete usage", index+1)
		}
	}
	return rec, nil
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
				if len(rec.Usage) > 0 {
					var snapshot struct {
						Summary       *SessionUsageSummary `json:"summary"`
						InputTokens   *uint64              `json:"inputTokens"`
						OutputTokens  *uint64              `json:"outputTokens"`
						Cost          *float64             `json:"cost"`
						CostBreakdown *UsageCost           `json:"costBreakdown"`
						ByModel       json.RawMessage      `json:"byModel"`
					}
					if json.Unmarshal(rec.Usage, &snapshot) == nil {
						usage := snapshot.Summary
						if usage == nil && snapshot.InputTokens != nil && snapshot.OutputTokens != nil && snapshot.Cost != nil {
							usage = &SessionUsageSummary{InputTokens: *snapshot.InputTokens, OutputTokens: *snapshot.OutputTokens, Cost: *snapshot.Cost, CostBreakdown: snapshot.CostBreakdown}
						}
						if usage != nil {
							edge.Usage = usage
							edge.ByModel = nil
							var models []ModelUsageSummary
							if len(snapshot.ByModel) > 0 && json.Unmarshal(snapshot.ByModel, &models) == nil {
								edge.ByModel = models
							}
						}
					}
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
