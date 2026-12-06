package daemon

import (
	"encoding/json"
	"math"
)

type usageModelKey struct{ provider, id string }

// MarshalJSON preserves the TypeScript Usage wire casing; the shared Usage
// struct predates the wire-format migration and has no JSON field tags.
func (u Usage) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Input       uint64    `json:"input"`
		Output      uint64    `json:"output"`
		CacheRead   uint64    `json:"cacheRead"`
		CacheWrite  uint64    `json:"cacheWrite"`
		TotalTokens uint64    `json:"totalTokens"`
		Cost        UsageCost `json:"cost"`
	}{u.Input, u.Output, u.CacheRead, u.CacheWrite, u.TotalTokens, u.Cost})
}

// UnmarshalJSON accepts the same explicit wire fields used by Rust/TypeScript.
func (u *Usage) UnmarshalJSON(data []byte) error {
	var value struct {
		Input       uint64    `json:"input"`
		Output      uint64    `json:"output"`
		CacheRead   uint64    `json:"cacheRead"`
		CacheWrite  uint64    `json:"cacheWrite"`
		TotalTokens uint64    `json:"totalTokens"`
		Cost        UsageCost `json:"cost"`
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	u.Input, u.Output, u.CacheRead, u.CacheWrite, u.TotalTokens, u.Cost = value.Input, value.Output, value.CacheRead, value.CacheWrite, value.TotalTokens, value.Cost
	return nil
}

type usageModelBucket struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	OwnUsage Usage  `json:"ownUsage"`
}

func emptyFoldUsage() Usage { return Usage{} }
func addFoldUsage(a *Usage, b Usage) {
	a.Input = saturatingAdd(a.Input, b.Input)
	a.Output = saturatingAdd(a.Output, b.Output)
	a.CacheRead = saturatingAdd(a.CacheRead, b.CacheRead)
	a.CacheWrite = saturatingAdd(a.CacheWrite, b.CacheWrite)
	a.TotalTokens = saturatingAdd(a.TotalTokens, b.TotalTokens)
	a.Cost.Input += b.Cost.Input
	a.Cost.Output += b.Cost.Output
	a.Cost.CacheRead += b.Cost.CacheRead
	a.Cost.CacheWrite += b.Cost.CacheWrite
	a.Cost.Total += b.Cost.Total
}
func subtractFoldUsage(a *Usage, b Usage) {
	if b.Input > a.Input {
		a.Input = 0
	} else {
		a.Input -= b.Input
	}
	if b.Output > a.Output {
		a.Output = 0
	} else {
		a.Output -= b.Output
	}
	if b.CacheRead > a.CacheRead {
		a.CacheRead = 0
	} else {
		a.CacheRead -= b.CacheRead
	}
	if b.CacheWrite > a.CacheWrite {
		a.CacheWrite = 0
	} else {
		a.CacheWrite -= b.CacheWrite
	}
	if b.TotalTokens > a.TotalTokens {
		a.TotalTokens = 0
	} else {
		a.TotalTokens -= b.TotalTokens
	}
	a.Cost.Input = math.Max(0, a.Cost.Input-b.Cost.Input)
	a.Cost.Output = math.Max(0, a.Cost.Output-b.Cost.Output)
	a.Cost.CacheRead = math.Max(0, a.Cost.CacheRead-b.Cost.CacheRead)
	a.Cost.CacheWrite = math.Max(0, a.Cost.CacheWrite-b.Cost.CacheWrite)
	a.Cost.Total = math.Max(0, a.Cost.Total-b.Cost.Total)
}
func usageRawMessage(value any) json.RawMessage {
	if raw, ok := value.(json.RawMessage); ok {
		return raw
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	return encoded
}
func usageRawObject(raw json.RawMessage) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(raw, &m)
	return m
}
func usageRawString(raw json.RawMessage) string { var s string; _ = json.Unmarshal(raw, &s); return s }
func rawUsage(raw json.RawMessage) Usage        { var u Usage; _ = json.Unmarshal(raw, &u); return u }
func usageAttributionRows(entries []SessionEntry, target string) []Usage {
	seen := map[string]bool{}
	out := []Usage{}
	for _, e := range entries {
		if e.Type != "child_usage_attributed" {
			continue
		}
		if e.ID != "" {
			if seen[e.ID] {
				continue
			}
			seen[e.ID] = true
		}
		if usageRawString(usageRawMessage(e.Fields["targetId"])) == target {
			var u Usage
			_ = json.Unmarshal(usageRawMessage(e.Fields["childUsage"]), &u)
			out = append(out, u)
		}
	}
	return out
}
func billedUsageRow(e SessionEntry) (Usage, *usageModelKey, bool) {
	fields := e.Fields
	var raw json.RawMessage
	if e.Type == "branch_summary" || e.Type == "compaction" {
		raw = usageRawMessage(fields["usage"])
	} else if e.Type == "custom" && usageRawString(usageRawMessage(fields["customType"])) == "model_usage" {
		data := usageRawObject(usageRawMessage(fields["data"]))
		raw = data["usage"]
		p, m := usageRawString(data["provider"]), usageRawString(data["modelId"])
		if p != "" && m != "" {
			k := usageModelKey{p, m}
			return rawUsage(raw), &k, len(raw) > 0
		}
	} else {
		return Usage{}, nil, false
	}
	if len(raw) == 0 {
		return Usage{}, nil, false
	}
	p, m := usageRawString(usageRawMessage(fields["provider"])), usageRawString(usageRawMessage(fields["modelId"]))
	var key *usageModelKey
	if p != "" && m != "" {
		k := usageModelKey{p, m}
		key = &k
	}
	return rawUsage(raw), key, true
}

// ComputeOwnAndTotalUsage folds the selected branch and removes child usage attributed to its assistant rows.
func ComputeOwnAndTotalUsage(branch []SessionEntry, allEntries []SessionEntry) (own, total Usage) {
	ids := map[string]bool{}
	for _, e := range branch {
		if e.Type == "message" {
			m := usageRawObject(usageRawMessage(e.Fields["message"]))
			if usageRawString(m["role"]) == "assistant" {
				ids[e.ID] = true
				var raw json.RawMessage
				raw = m["usage"]
				if len(raw) > 0 {
					addFoldUsage(&total, rawUsage(raw))
				}
				continue
			}
		}
		if u, _, ok := billedUsageRow(e); ok {
			addFoldUsage(&total, u)
		}
	}
	own = total
	for id := range ids {
		for _, u := range usageAttributionRows(allEntries, id) {
			subtractFoldUsage(&own, u)
		}
	}
	return
}

// ComputeOwnUsageByModel returns nil if any billed usage cannot be assigned or buckets fail reconciliation.
func ComputeOwnUsageByModel(branch, allEntries []SessionEntry, own Usage, initialModel *usageModelKey) []usageModelBucket {
	order := []usageModelKey{}
	indices := map[usageModelKey]int{}
	buckets := []usageModelBucket{}
	current := initialModel
	assistants := map[string]int{}
	unresolved := false
	bucket := func(k *usageModelKey) int {
		if k == nil {
			return -1
		}
		if i, ok := indices[*k]; ok {
			return i
		}
		i := len(buckets)
		indices[*k] = i
		order = append(order, *k)
		buckets = append(buckets, usageModelBucket{Provider: k.provider, ID: k.id})
		return i
	}
	for _, e := range branch {
		switch e.Type {
		case "model_change":
			p, m := usageRawString(usageRawMessage(e.Fields["provider"])), usageRawString(usageRawMessage(e.Fields["modelId"]))
			if p != "" && m != "" {
				current = &usageModelKey{p, m}
			} else {
				current = nil
			}
		case "message":
			m := usageRawObject(usageRawMessage(e.Fields["message"]))
			if usageRawString(m["role"]) != "assistant" || len(m["usage"]) == 0 {
				continue
			}
			p, mid := usageRawString(m["provider"]), usageRawString(m["model"])
			key := current
			if p != "" && mid != "" {
				key = &usageModelKey{p, mid}
			}
			i := bucket(key)
			if i < 0 {
				unresolved = true
			} else {
				addFoldUsage(&buckets[i].OwnUsage, rawUsage(m["usage"]))
				assistants[e.ID] = i
			}
		default:
			u, k, ok := billedUsageRow(e)
			if !ok {
				continue
			}
			if k == nil {
				k = current
			}
			i := bucket(k)
			if i < 0 {
				unresolved = true
			} else {
				addFoldUsage(&buckets[i].OwnUsage, u)
			}
		}
	}
	if unresolved {
		return nil
	}
	seenAttributions := map[string]bool{}
	for _, e := range allEntries {
		if e.Type != "child_usage_attributed" {
			continue
		}
		if e.ID != "" {
			if seenAttributions[e.ID] {
				continue
			}
			seenAttributions[e.ID] = true
		}
		target := usageRawString(usageRawMessage(e.Fields["targetId"]))
		i, ok := assistants[target]
		if !ok {
			continue
		}
		var u Usage
		_ = json.Unmarshal(usageRawMessage(e.Fields["childUsage"]), &u)
		subtractFoldUsage(&buckets[i].OwnUsage, u)
	}
	var sum Usage
	for _, b := range buckets {
		addFoldUsage(&sum, b.OwnUsage)
	}
	if sum.Input != own.Input || sum.Output != own.Output || sum.CacheRead != own.CacheRead || sum.CacheWrite != own.CacheWrite || sum.TotalTokens != own.TotalTokens {
		return nil
	}
	costs := [][2]float64{{sum.Cost.Input, own.Cost.Input}, {sum.Cost.Output, own.Cost.Output}, {sum.Cost.CacheRead, own.Cost.CacheRead}, {sum.Cost.CacheWrite, own.Cost.CacheWrite}, {sum.Cost.Total, own.Cost.Total}}
	for _, c := range costs {
		if math.Abs(c[0]-c[1]) > 1e-9*(1+math.Max(c[0], c[1])) {
			return nil
		}
	}
	return buckets
}

// ModelUsageSummary is the per-serving-model view used by deleted-session
// accounting. Its totals reconcile against the whole-file session summary.
type ModelUsageSummary struct {
	Provider   string  `json:"provider"`
	ID         string  `json:"id"`
	Input      uint64  `json:"input"`
	Output     uint64  `json:"output"`
	CacheRead  uint64  `json:"cacheRead"`
	CacheWrite uint64  `json:"cacheWrite"`
	Cost       float64 `json:"cost"`
}

// OwnUsageByModelOf reads a transcript and returns its branch usage split by
// model only when every usage row is attributable and totals reconcile.
func OwnUsageByModelOf(path string, summary SessionUsageSummary) ([]ModelUsageSummary, bool) {
	store, err := OpenSessionFile(path)
	if err != nil {
		return nil, false
	}
	branch, _ := store.BranchPath(store.LeafID)
	entries := runtimeEntries(store.Entries)
	branchEntries := runtimeEntries(branch)
	own, _ := ComputeOwnAndTotalUsage(branchEntries, entries)
	boundaryModel := store.WindowBoundaryModel()
	var boundary *usageModelKey
	if boundaryModel != nil {
		boundary = &usageModelKey{provider: boundaryModel[0], id: boundaryModel[1]}
	}
	buckets := ComputeOwnUsageByModel(branchEntries, entries, own, boundary)
	if buckets == nil {
		return nil, false
	}
	models := make([]ModelUsageSummary, 0, len(buckets))
	var input, output uint64
	var cost float64
	for _, bucket := range buckets {
		u := bucket.OwnUsage
		models = append(models, ModelUsageSummary{Provider: bucket.Provider, ID: bucket.ID, Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, Cost: u.Cost.Total})
		input = saturatingAdd(input, saturatingAdd(u.Input, saturatingAdd(u.CacheRead, u.CacheWrite)))
		output = saturatingAdd(output, u.Output)
		cost += u.Cost.Total
	}
	if input != summary.InputTokens || output != summary.OutputTokens || math.Abs(cost-summary.Cost) > 1e-9*(1+math.Max(cost, summary.Cost)) {
		return nil, false
	}
	return models, true
}
