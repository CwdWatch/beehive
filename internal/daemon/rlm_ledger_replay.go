package daemon

import (
	"encoding/json"
	"fmt"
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
		key := rec.ChildID + "\x00" + rec.Child
		if ix, ok := indices[key]; ok {
			edge := &edges[ix]
			switch rec.Op {
			case "rename":
				edge.Name = rec.Name
			case "delete":
				edge.Deleted = true
				edge.DeleteReason = rec.Reason
			}
			continue
		}
		if rec.Op == "spawn" {
			indices[key] = len(edges)
			edges = append(edges, ReplayLedgerEdge{ChildID: rec.ChildID, Parent: rec.Parent, Child: rec.Child, Depth: rec.Depth, Name: rec.Name})
		}
	}
	return edges, errs
}
