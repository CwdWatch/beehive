package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
)

const (
	labelMaxChars          = 80
	ellipsis               = "..."
	RlmSessionArtifactsDir = "session-artifacts"
)

// ContextLedger contains durable deletion and factory-edge facts used while
// constructing the persisted /context tree.
type ContextLedger struct {
	Tombstoned      map[string]map[string]struct{}
	TombstonedFiles map[string]struct{}
	Deleted         map[string][]DeletedChildUsage
	Factory         map[string]RlmFactoryTag
	Children        map[string][]RlmLedgerEdge
}

func NewContextLedger(ledger *RlmSpawnLedger) ContextLedger {
	facts := ContextLedger{Tombstoned: map[string]map[string]struct{}{}, TombstonedFiles: map[string]struct{}{}, Deleted: map[string][]DeletedChildUsage{}, Factory: map[string]RlmFactoryTag{}, Children: map[string][]RlmLedgerEdge{}}
	edges, deleted, err := ledger.EdgesWithDeletedChildren()
	if err != nil {
		return facts
	}
	live := map[string]struct{}{}
	for _, edge := range edges {
		if edge.Deleted == nil {
			live[core.SessionIDFromRef(edge.Child)] = struct{}{}
		}
	}
	for _, edge := range edges {
		if edge.Deleted == nil {
			parent := core.SessionIDFromRef(edge.Parent)
			facts.Children[parent] = append(facts.Children[parent], edge)
		}
		child := core.SessionIDFromRef(edge.Child)
		if edge.Factory == nil {
			delete(facts.Factory, child)
		} else {
			facts.Factory[child] = *edge.Factory
		}
		if edge.Deleted != nil {
			if _, ok := live[child]; !ok {
				facts.TombstonedFiles[child] = struct{}{}
			}
			parent := core.SessionIDFromRef(edge.Parent)
			if facts.Tombstoned[parent] == nil {
				facts.Tombstoned[parent] = map[string]struct{}{}
			}
			facts.Tombstoned[parent][edge.ChildID] = struct{}{}
		}
	}
	for parent, children := range deleted {
		facts.Deleted[core.SessionIDFromRef(parent)] = children
	}
	return facts
}

func (facts ContextLedger) TombstonedIDs(parent string) map[string]struct{} {
	ids := facts.Tombstoned[core.SessionIDFromRef(parent)]
	out := map[string]struct{}{}
	for id := range ids {
		out[id] = struct{}{}
	}
	return out
}
func (facts ContextLedger) IsTombstonedFile(path string) bool {
	_, ok := facts.TombstonedFiles[core.SessionIDFromRef(path)]
	return ok
}
func (facts ContextLedger) tag(node map[string]any, file string) {
	if tag, ok := facts.Factory[core.SessionIDFromRef(file)]; ok {
		node["factory"] = tag
	}
}

func (facts ContextLedger) DeletedNodes(parent string) []any {
	children := facts.Deleted[core.SessionIDFromRef(parent)]
	nodes := make([]any, 0, len(children))
	for _, child := range children {
		summary := child.Usage
		input, cacheRead, cacheWrite := summary.InputTokens, uint64(0), uint64(0)
		var buckets []any
		if child.ByModel != nil {
			buckets = make([]any, 0, len(child.ByModel))
			input = 0
			for _, model := range child.ByModel {
				input += model.Input
				cacheRead += model.CacheRead
				cacheWrite += model.CacheWrite
				buckets = append(buckets, map[string]any{"provider": model.Provider, "id": model.ID, "ownUsage": usageValue(model.Input, model.Output, model.CacheRead, model.CacheWrite, model.Cost)})
			}
		}
		usage := usageValue(input, summary.OutputTokens, cacheRead, cacheWrite, summary.Cost)
		node := map[string]any{"id": "deleted:" + child.ChildFile, "label": child.Name, "status": "deleted", "deleted": true, "ownUsage": usage, "totalUsage": usage, "children": []any{}}
		if child.Factory != nil {
			node["factory"] = *child.Factory
		}
		if child.ByModel != nil {
			node["ownUsageByModel"] = buckets
		}
		nodes = append(nodes, node)
	}
	return nodes
}

func usageValue(input, output, cacheRead, cacheWrite uint64, cost float64) map[string]any {
	return map[string]any{"input": input, "output": output, "cacheRead": cacheRead, "cacheWrite": cacheWrite, "totalTokens": input + output + cacheRead + cacheWrite, "cost": map[string]any{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0, "total": cost}}
}

func SessionArtifactsDir(agentDir string) string {
	return filepath.Join(agentDir, RlmSessionArtifactsDir)
}

func loadContextTreeChildWithPath(artifactsRoot, ref, childID string, registry *core.ModelRegistry, ledger ContextLedger) (string, map[string]any) {
	// Deleted usage comes from the ledger. Keep the identity for stale roster
	// exclusion without replaying the transcript or its descendants.
	if ledger.IsTombstonedFile(ref) {
		return core.SessionIDFromRef(ref), nil
	}
	transcripts, err := core.TranscriptsForHome(filepath.Dir(artifactsRoot))
	if err != nil {
		return "", nil
	}
	store, err := OpenSessionTranscript(transcripts, ref)
	if err != nil {
		return "", nil
	}
	branch := store.BranchBridged()
	allEntries := runtimeEntries(store.Entries)
	usageBranch := runtimeEntries(branch)
	own, total := ComputeOwnAndTotalUsage(usageBranch, allEntries)
	var boundaryModel *usageModelKey
	if model := store.WindowBoundaryModel(); model != nil {
		boundaryModel = &usageModelKey{provider: model[0], id: model[1]}
	}
	byModel := ComputeOwnUsageByModel(usageBranch, allEntries, own, boundaryModel)
	label := ""
	for _, entry := range branch {
		if value, ok := branchUserLabel(entry); ok && value != "" {
			label = value
			break
		}
	}
	if label == "" {
		label = "child agent"
	}
	node := map[string]any{"id": childID, "label": label, "status": statusFromBranch(branch), "ownUsage": own, "totalUsage": total, "children": []any{}}
	if provider, model, ok := branchModel(branch); ok {
		node["model"] = map[string]any{"provider": provider, "id": model}
		if usage := StoreContextUsage(store, contextWindowOf(registry, provider, model)); usage != nil {
			node["contextUsage"] = contextUsageWire(usage)
		}
	}
	if byModel != nil {
		node["ownUsageByModel"] = byModel
	}
	ledger.tag(node, store.Path)
	children := LoadContextTreeChildren(artifactsRoot, store.Header.ID, registry, ledger.TombstonedIDs(store.Path), ledger)
	children = append(children, ledger.DeletedNodes(store.Path)...)
	node["children"] = children
	return store.Path, node
}

func LoadContextTreeChildren(artifactsRoot, sessionID string, registry *core.ModelRegistry, skipIDs map[string]struct{}, ledger ContextLedger) []any {
	transcripts, err := core.TranscriptsForHome(filepath.Dir(artifactsRoot))
	if err != nil {
		return nil
	}
	parent := core.SessionIDFromRef(sessionID)
	rows, err := transcripts.List(context.Background(), &parent)
	if err != nil {
		return nil
	}
	ids := make(map[string]string)
	for _, edge := range ledger.Children[parent] {
		ids[core.SessionIDFromRef(edge.Child)] = edge.ChildID
	}
	seen := make(map[string]bool)
	out := []any{}
	for _, row := range rows {
		id := ids[row.ID]
		if id == "" {
			id = row.ID
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		if _, skip := skipIDs[id]; skip {
			continue
		}
		_, node := loadContextTreeChildWithPath(artifactsRoot, row.ID, id, registry, ledger)
		if node != nil {
			out = append(out, node)
		}
	}
	return out
}
func branchUserLabel(entry SessionStoreEntry) (string, bool) {
	var message map[string]any
	if json.Unmarshal(entry.Fields["message"], &message) != nil || message["role"] != "user" {
		return "", false
	}
	var text string
	switch content := message["content"].(type) {
	case string:
		text = content
	case []any:
		parts := []string{}
		for _, raw := range content {
			block, ok := raw.(map[string]any)
			if ok && block["type"] == "text" {
				if v, ok := block["text"].(string); ok {
					parts = append(parts, v)
				}
			}
		}
		text = strings.Join(parts, "\n")
	default:
		return "", false
	}
	return compactLabel(strings.Join(strings.Fields(text), " ")), true
}
func compactLabel(text string) string {
	chars := []rune(text)
	if len(chars) <= labelMaxChars {
		return text
	}
	return strings.TrimRight(string(chars[:labelMaxChars-len(ellipsis)]), " \t\n\r") + ellipsis
}
func statusFromBranch(branch []SessionStoreEntry) string {
	for i := len(branch) - 1; i >= 0; i-- {
		var message map[string]any
		if json.Unmarshal(branch[i].Fields["message"], &message) != nil || message["role"] != "assistant" {
			continue
		}
		switch message["stopReason"] {
		case "error":
			return "error"
		case "aborted":
			return "cancelled"
		default:
			return "done"
		}
	}
	return "done"
}
func branchModel(branch []SessionStoreEntry) (string, string, bool) {
	for i := len(branch) - 1; i >= 0; i-- {
		e := branch[i]
		if e.Type != "model_change" {
			continue
		}
		var provider, model string
		_ = json.Unmarshal(e.Fields["provider"], &provider)
		_ = json.Unmarshal(e.Fields["modelId"], &model)
		return provider, model, true
	}
	return "", "", false
}
func contextWindowOf(registry *core.ModelRegistry, provider, modelID string) *uint64 {
	for _, model := range registry.GetAll() {
		if model.Provider == provider && model.ID == modelID && model.ContextWindow > 0 {
			window := model.ContextWindow
			return &window
		}
	}
	return nil
}
