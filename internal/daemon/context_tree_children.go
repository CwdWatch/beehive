package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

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
}

func NewContextLedger(ledger *RlmSpawnLedger) ContextLedger {
	facts := ContextLedger{Tombstoned: map[string]map[string]struct{}{}, TombstonedFiles: map[string]struct{}{}, Deleted: map[string][]DeletedChildUsage{}, Factory: map[string]RlmFactoryTag{}}
	edges, deleted, err := ledger.EdgesWithDeletedChildren()
	if err != nil {
		return facts
	}
	live := map[string]struct{}{}
	for _, edge := range edges {
		if edge.Deleted == nil {
			live[CanonicalSessionPath(edge.Child)] = struct{}{}
		}
	}
	for _, edge := range edges {
		child := CanonicalSessionPath(edge.Child)
		if edge.Factory == nil {
			delete(facts.Factory, child)
		} else {
			facts.Factory[child] = *edge.Factory
		}
		if edge.Deleted != nil {
			if _, ok := live[child]; !ok {
				facts.TombstonedFiles[child] = struct{}{}
			}
			parent := CanonicalSessionPath(edge.Parent)
			if facts.Tombstoned[parent] == nil {
				facts.Tombstoned[parent] = map[string]struct{}{}
			}
			facts.Tombstoned[parent][edge.ChildID] = struct{}{}
		}
	}
	for parent, children := range deleted {
		facts.Deleted[parent] = children
	}
	return facts
}

func (facts ContextLedger) TombstonedIDs(parent string) map[string]struct{} {
	ids := facts.Tombstoned[CanonicalSessionPath(parent)]
	out := map[string]struct{}{}
	for id := range ids {
		out[id] = struct{}{}
	}
	return out
}
func (facts ContextLedger) IsTombstonedFile(path string) bool {
	_, ok := facts.TombstonedFiles[CanonicalSessionPath(path)]
	return ok
}
func (facts ContextLedger) tag(node map[string]any, file string) {
	if tag, ok := facts.Factory[CanonicalSessionPath(file)]; ok {
		node["factory"] = tag
	}
}

func (facts ContextLedger) DeletedNodes(parent string) []any {
	children := facts.Deleted[CanonicalSessionPath(parent)]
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

func LoadContextTreeChild(artifactsRoot, childDir string, registry *core.ModelRegistry, ledger ContextLedger) map[string]any {
	path, node := loadContextTreeChildWithPath(artifactsRoot, childDir, registry, ledger)
	if path == "" || ledger.IsTombstonedFile(path) {
		return nil
	}
	return node
}

func loadContextTreeChildWithPath(artifactsRoot, childDir string, registry *core.ModelRegistry, ledger ContextLedger) (string, map[string]any) {
	var store *SessionFile
	for _, path := range newestSessionFiles(childDir) {
		candidate, err := OpenSessionFile(path)
		if err == nil {
			store = candidate
			break
		}
	}
	if store == nil {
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
	node := map[string]any{"id": filepath.Base(childDir), "label": label, "status": statusFromBranch(branch), "ownUsage": own, "totalUsage": total, "children": []any{}}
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
	out := []any{}
	for _, dir := range childSessionDirs(filepath.Join(artifactsRoot, sessionID)) {
		if _, skip := skipIDs[filepath.Base(dir)]; skip {
			continue
		}
		if n := LoadContextTreeChild(artifactsRoot, dir, registry, ledger); n != nil {
			out = append(out, n)
		}
	}
	return out
}
func childSessionDirs(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type item struct {
		path string
		time time.Time
	}
	items := []item{}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "sub-") {
			continue
		}
		info, err := e.Info()
		if err == nil && info.IsDir() {
			items = append(items, item{filepath.Join(dir, e.Name()), info.ModTime()})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].time.Before(items[j].time) })
	out := make([]string, 0, len(items))
	for _, x := range items {
		out = append(out, x.path)
	}
	return out
}
func newestSessionFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type item struct {
		path string
		time time.Time
	}
	items := []item{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		info, err := e.Info()
		if err == nil {
			items = append(items, item{filepath.Join(dir, e.Name()), info.ModTime()})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].time.After(items[j].time) })
	out := make([]string, 0, len(items))
	for _, x := range items {
		out = append(out, x.path)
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
