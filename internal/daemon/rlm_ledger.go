package daemon

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

const (
	RLM_LEDGER_DIR         = "rlm-ledger"
	RLM_LEDGER_MAX_BYTES   = 32 << 20
	RLM_LEDGER_MAX_RECORDS = 100000
)

type RlmFactoryTag struct {
	SpecID string `json:"specId"`
	RunID  string `json:"runId"`
}
type RLMFactoryTag = RlmFactoryTag
type RlmSpawnLedger = RLMChildLedger
type RlmLedgerDeleteReason string

const (
	RlmLedgerDeleteUser           RlmLedgerDeleteReason = "user"
	RlmLedgerDeleteParentTeardown RlmLedgerDeleteReason = "parent-teardown"
	RlmLedgerDeleteRevoked        RlmLedgerDeleteReason = "revoked"
	RlmLedgerDeleteGC             RlmLedgerDeleteReason = "gc"
)

func RlmLedgerDeleteReasonFromWire(value string) (RlmLedgerDeleteReason, bool) {
	reason := RlmLedgerDeleteReason(value)
	switch reason {
	case RlmLedgerDeleteUser, RlmLedgerDeleteParentTeardown, RlmLedgerDeleteRevoked, RlmLedgerDeleteGC:
		return reason, true
	default:
		return "", false
	}
}

type RlmSpawnInput struct {
	ChildID string
	Parent  string
	Child   string
	Depth   uint32
	Name    string
	Factory *RlmFactoryTag
}
type RlmLedgerEdge struct {
	ChildID             string
	Parent              string
	Child               string
	Depth               uint32
	Name                string
	Deleted             *RlmLedgerDeleteReason
	DeletedUsage        *SessionUsageSummary
	DeletedUsageByModel []ModelUsageSummary
	Factory             *RlmFactoryTag
}
type DeletedChildUsage struct {
	ChildID   string
	ChildFile string
	Name      string
	Usage     DeletedSessionUsage
	ByModel   []DeletedModelUsage
	Factory   *RlmFactoryTag
}
type DeletedSessionUsage struct {
	InputTokens   uint64
	OutputTokens  uint64
	Cost          float64
	CostBreakdown *UsageCost
}
type DeletedModelUsage struct {
	Provider   string
	ID         string
	Input      uint64
	Output     uint64
	CacheRead  uint64
	CacheWrite uint64
	Cost       float64
}
type RLMChildLedger struct {
	mu            sync.Mutex
	seedMu        sync.Mutex
	seedAttempted bool
	path          string
	agentDir      string
	sessionsDir   string
}

func rlmLedgerPath(agentDir, sessionsDir string) string {
	canonicalSessionsDir := CanonicalSessionPath(sessionsDir)
	return filepath.Join(agentDir, RLM_LEDGER_DIR, HashKey(canonicalSessionsDir, 16)+".jsonl")
}

func NewRLMChildLedger(agentDir, sessionsDir string) *RLMChildLedger {
	return &RLMChildLedger{
		path:        rlmLedgerPath(agentDir, sessionsDir),
		agentDir:    agentDir,
		sessionsDir: sessionsDir,
	}
}

// ResolveLiveSessionPath resolves a ledger path by current path or durable session ID.
// It mirrors the daemon's artifact layout: <agent>/session-artifacts/<partition>/<partition>/<session>.jsonl.
func (l *RLMChildLedger) ResolveLiveSessionPath(recorded string) (string, bool) {
	if info, err := os.Stat(recorded); err == nil && info.Mode().IsRegular() {
		return CanonicalSessionPath(recorded), true
	}
	stem := strings.TrimSuffix(filepath.Base(recorded), filepath.Ext(recorded))
	if stem == "" {
		return "", false
	}
	candidate := filepath.Join(l.sessionsDir, stem+".jsonl")
	if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
		return CanonicalSessionPath(candidate), true
	}
	root := filepath.Join(l.agentDir, RlmSessionArtifactsDir)
	parents, err := os.ReadDir(root)
	if err != nil {
		return "", false
	}
	for _, parent := range parents {
		if !parent.IsDir() {
			continue
		}
		subs, err := os.ReadDir(filepath.Join(root, parent.Name()))
		if err != nil {
			continue
		}
		for _, sub := range subs {
			if !sub.IsDir() {
				continue
			}
			path := filepath.Join(root, parent.Name(), sub.Name(), stem+".jsonl")
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				return CanonicalSessionPath(path), true
			}
		}
	}
	return "", false
}

// EdgeIsLive reports whether an edge's child still resolves to a live session file.
func (l *RLMChildLedger) EdgeIsLive(childID string, child string) bool {
	canonical := CanonicalSessionPath(child)
	edges, _, err := l.Read()
	if err != nil {
		return false
	}
	for _, edge := range edges {
		if edge.ChildID != childID || edge.Deleted || CanonicalSessionPath(edge.Child) != canonical {
			continue
		}
		if _, childOK := l.ResolveLiveSessionPath(edge.Child); !childOK {
			continue
		}
		if _, parentOK := l.ResolveLiveSessionPath(edge.Parent); parentOK {
			return true
		}
	}
	return false
}

func (l *RLMChildLedger) Edges(includeDeleted bool) ([]RlmLedgerEdge, error) {
	edges, _, err := l.Read()
	if err != nil {
		return nil, err
	}
	out := make([]RlmLedgerEdge, 0, len(edges))
	for _, edge := range edges {
		if !includeDeleted && edge.Deleted {
			continue
		}
		record := RlmLedgerEdge{ChildID: edge.ChildID, Parent: edge.Parent, Child: edge.Child, Depth: edge.Depth, Name: edge.Name, Factory: edge.Factory}
		if edge.Deleted {
			reason := RlmLedgerDeleteReason(edge.DeleteReason)
			record.Deleted = &reason
			record.DeletedUsage = edge.Usage
			if edge.Usage != nil && edge.ByModel != nil {
				record.DeletedUsageByModel = edge.ByModel
			}
		}
		out = append(out, record)
	}
	return out, nil
}

func (l *RLMChildLedger) LiveEdges() ([]RlmLedgerEdge, error) {
	edges, err := l.Edges(false)
	if err != nil {
		return nil, err
	}
	out := make([]RlmLedgerEdge, 0, len(edges))
	for _, edge := range edges {
		parent, parentOK := l.ResolveLiveSessionPath(edge.Parent)
		child, childOK := l.ResolveLiveSessionPath(edge.Child)
		if !parentOK || !childOK {
			continue
		}
		edge.Parent, edge.Child = parent, child
		out = append(out, edge)
	}
	return out, nil
}

func (l *RLMChildLedger) LiveEdgesOfParent(parentFile string) ([]RlmLedgerEdge, error) {
	parent := CanonicalSessionPath(parentFile)
	edges, err := l.LiveEdges()
	if err != nil {
		return nil, err
	}
	out := edges[:0]
	for _, edge := range edges {
		if CanonicalSessionPath(edge.Parent) == parent {
			out = append(out, edge)
		}
	}
	return out, nil
}

// FamilyEdges returns live ledger descendants of roots in traversal order.
func (l *RLMChildLedger) FamilyEdges(roots []string) ([]RlmLedgerEdge, error) {
	rows, _, err := l.Read()
	if err != nil {
		return nil, err
	}
	type node struct{ canonical, reachedBy string }
	queue := make([]node, 0, len(roots))
	visited := make(map[string]struct{})
	for _, root := range roots {
		canonical := CanonicalSessionPath(root)
		if _, seen := visited[canonical]; !seen {
			visited[canonical] = struct{}{}
			queue = append(queue, node{canonical: canonical, reachedBy: root})
		}
	}
	var edges []RlmLedgerEdge
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		for _, row := range rows {
			if row.Deleted {
				continue
			}
			parent, ok := l.ResolveLiveSessionPath(row.Parent)
			if !ok || CanonicalSessionPath(parent) != current.canonical {
				continue
			}
			child, ok := l.ResolveLiveSessionPath(row.Child)
			if !ok {
				continue
			}
			child = CanonicalSessionPath(child)
			if _, seen := visited[child]; seen {
				continue
			}
			visited[child] = struct{}{}
			edges = append(edges, RlmLedgerEdge{ChildID: row.ChildID, Parent: current.canonical, Child: child, Depth: row.Depth, Name: row.Name})
			queue = append(queue, node{canonical: child, reachedBy: row.Child})
		}
	}
	return edges, nil
}

// Append writes one v1 record as a single O_APPEND write.
func (l *RLMChildLedger) Append(record map[string]any) error {
	l.seedOnce()
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(l.path), 0700); err != nil {
		return err
	}
	record["v"] = 1
	if op, _ := record["op"].(string); op == "spawn" {
		childID, _ := record["childId"].(string)
		parent, _ := record["parent"].(string)
		child, _ := record["child"].(string)
		name, _ := record["name"].(string)
		depth, _ := record["depth"].(uint32)
		if depth == 0 {
			switch value := record["depth"].(type) {
			case int:
				if value > 0 && uint64(value) <= uint64(^uint32(0)) {
					depth = uint32(value)
				}
			case uint64:
				if value > 0 && value <= uint64(^uint32(0)) {
					depth = uint32(value)
				}
			case float64:
				if value >= 1 && value <= float64(^uint32(0)) && value == float64(uint32(value)) {
					depth = uint32(value)
				}
			}
		}
		if childID == "" || parent == "" || child == "" || name == "" || depth == 0 {
			return fmt.Errorf("RLM ledger: invalid spawn for %s (depth %d)", childID, depth)
		}
		canonicalChild := CanonicalSessionPath(child)
		edges, _, err := l.readUnlocked()
		if err != nil {
			return err
		}
		for _, edge := range edges {
			if !edge.Deleted && CanonicalSessionPath(edge.Child) == canonicalChild && edge.ChildID != childID {
				return fmt.Errorf("RLM ledger: duplicate child session path %s (already %s)", canonicalChild, edge.ChildID)
			}
		}
		record["parent"], record["child"] = CanonicalSessionPath(parent), canonicalChild
	}
	payload, err := json.Marshal(record)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	stat, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	if stat.Size() == 0 {
		header, marshalErr := json.Marshal(map[string]any{"v": 1, "op": "meta", "at": NowISO(), "sessionsDir": CanonicalSessionPath(l.sessionsDir)})
		if marshalErr != nil {
			_ = f.Close()
			return marshalErr
		}
		if _, err = f.Write(append(header, '\n')); err != nil {
			_ = f.Close()
			return err
		}
	} else {
		last := []byte{0}
		if _, err = f.ReadAt(last, stat.Size()-1); err != nil {
			_ = f.Close()
			return err
		}
		if last[0] != '\n' {
			payload = append([]byte{'\n'}, payload...)
		}
	}
	n, writeErr := f.Write(payload)
	if writeErr == nil && n != len(payload) {
		writeErr = fmt.Errorf("short RLM ledger append")
	}
	if writeErr == nil {
		writeErr = f.Sync()
	}
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func (l *RLMChildLedger) readUnlocked() ([]ReplayLedgerEdge, []error, error) {
	return l.Read()
}

// seedOnce imports old per-parent registries only when no ledger exists.
func (l *RLMChildLedger) seedOnce() {
	l.seedMu.Lock()
	defer l.seedMu.Unlock()
	if l.seedAttempted {
		return
	}
	l.seedAttempted = true
	if _, err := os.Stat(l.path); err == nil {
		return
	}
	entries, err := os.ReadDir(l.sessionsDir)
	if err != nil {
		return
	}
	type queued struct {
		path  string
		depth uint32
	}
	queue := make([]queued, 0)
	for _, entry := range entries {
		path := filepath.Join(l.sessionsDir, entry.Name())
		if !entry.IsDir() && filepath.Ext(path) == ".jsonl" {
			queue = append(queue, queued{path: path})
		}
	}
	sort.Slice(queue, func(i, j int) bool { return queue[i].path < queue[j].path })
	visited := map[string]bool{}
	for _, item := range queue {
		visited[CanonicalSessionPath(item.path)] = true
	}
	var records []any
	for len(queue) > 0 {
		item := queue[0]
		queue = queue[1:]
		for _, entry := range ReadLegacyRLMSubagentRegistry(item.path) {
			if entry.Status == "deleted" || entry.ChildID == "" {
				continue
			}
			child := CanonicalSessionPath(entry.SessionFile)
			if visited[child] {
				continue
			}
			visited[child] = true
			depth := entry.RLMDepth
			if depth == 0 {
				depth = item.depth + 1
			}
			records = append(records, map[string]any{"v": 1, "op": "spawn", "at": NowISO(), "childId": entry.ChildID, "parent": CanonicalSessionPath(item.path), "child": child, "depth": depth, "name": entry.SessionName})
			queue = append(queue, queued{path: entry.SessionFile, depth: depth})
		}
	}
	if len(records) == 0 {
		return
	}
	payload, err := json.Marshal(map[string]any{"v": 1, "op": "meta", "at": NowISO(), "sessionsDir": CanonicalSessionPath(l.sessionsDir)})
	if err != nil {
		return
	}
	data := append(payload, '\n')
	for _, record := range records {
		line, marshalErr := json.Marshal(record)
		if marshalErr != nil {
			return
		}
		data = append(data, line...)
		data = append(data, '\n')
	}
	if int64(len(data)) > RLM_LEDGER_MAX_BYTES || len(records)+1 > RLM_LEDGER_MAX_RECORDS {
		return
	}
	if err = os.MkdirAll(filepath.Dir(l.path), 0700); err != nil {
		return
	}
	temp, err := os.CreateTemp(filepath.Dir(l.path), "ledger-seed-*.tmp")
	if err != nil {
		return
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err = temp.Write(data); err != nil {
		_ = temp.Close()
		return
	}
	if err = temp.Sync(); err != nil {
		_ = temp.Close()
		return
	}
	if err = temp.Close(); err != nil {
		return
	}
	_ = os.Link(name, l.path)
}

// Read replays bounded ledger records, skipping malformed lines but failing closed on size/count limits.
func (l *RLMChildLedger) Read() ([]ReplayLedgerEdge, []error, error) {
	l.seedOnce()
	stat, err := os.Stat(l.path)
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if stat.Size() > RLM_LEDGER_MAX_BYTES {
		return nil, nil, fmt.Errorf("RLM ledger exceeds size limit")
	}
	f, err := os.Open(l.path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 4096), int(RLM_LEDGER_MAX_BYTES))
	data := make([]byte, 0, stat.Size())
	count := 0
	for scanner.Scan() {
		count++
		if count > RLM_LEDGER_MAX_RECORDS {
			return nil, nil, fmt.Errorf("RLM ledger exceeds record limit")
		}
		data = append(data, scanner.Bytes()...)
		data = append(data, '\n')
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, err
	}
	edges, errs := ReplayLedger(data)
	return edges, errs, nil
}

// EdgesWithDeletedChildren returns replayed topology and the deleted usage facts grouped by parent.
func (l *RLMChildLedger) EdgesWithDeletedChildren() ([]RlmLedgerEdge, map[string][]DeletedChildUsage, error) {
	edges, _, err := l.Read()
	if err != nil {
		return nil, nil, err
	}
	out := make([]RlmLedgerEdge, 0, len(edges))
	deleted := map[string][]DeletedChildUsage{}
	for _, edge := range edges {
		row := RlmLedgerEdge{ChildID: edge.ChildID, Parent: edge.Parent, Child: edge.Child, Depth: edge.Depth, Name: edge.Name, Factory: edge.Factory}
		if edge.Deleted {
			reason := RlmLedgerDeleteReason(edge.DeleteReason)
			row.Deleted = &reason
			row.DeletedUsage = edge.Usage
			if edge.Usage != nil && edge.ByModel != nil {
				row.DeletedUsageByModel = edge.ByModel
			}
			if edge.Usage != nil {
				usage := DeletedSessionUsage{InputTokens: edge.Usage.InputTokens, OutputTokens: edge.Usage.OutputTokens, Cost: edge.Usage.Cost}
				byModel := make([]DeletedModelUsage, 0, len(edge.ByModel))
				for _, model := range edge.ByModel {
					byModel = append(byModel, DeletedModelUsage{Provider: model.Provider, ID: model.ID, Input: model.Input, Output: model.Output, CacheRead: model.CacheRead, CacheWrite: model.CacheWrite, Cost: model.Cost})
				}
				deleted[CanonicalSessionPath(edge.Parent)] = append(deleted[CanonicalSessionPath(edge.Parent)], DeletedChildUsage{ChildID: edge.ChildID, ChildFile: edge.Child, Name: edge.Name, Usage: usage, ByModel: byModel, Factory: edge.Factory})
			}
		}
		out = append(out, row)
	}
	return out, deleted, nil
}

func (l *RLMChildLedger) AppendSpawn(input RlmSpawnInput) error {
	record := map[string]any{"op": "spawn", "at": NowISO(), "childId": input.ChildID, "parent": input.Parent, "child": input.Child, "depth": input.Depth, "name": input.Name}
	if input.Factory != nil {
		record["factory"] = input.Factory
	}
	return l.Append(record)
}

func (l *RLMChildLedger) AppendRename(childID, childFile, name string) error {
	return l.Append(map[string]any{"op": "rename", "at": NowISO(), "childId": childID, "child": childFile, "name": name})
}

func (l *RLMChildLedger) AppendRenameByChildPath(childFile, name string) error {
	edges, _, err := l.Read()
	if err != nil {
		return err
	}
	target := CanonicalSessionPath(childFile)
	for _, edge := range edges {
		if !edge.Deleted && CanonicalSessionPath(edge.Child) == target {
			if err := l.AppendRename(edge.ChildID, target, name); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l *RLMChildLedger) AppendDelete(childID, childFile string, reason RlmLedgerDeleteReason) error {
	if reason != RlmLedgerDeleteUser && reason != RlmLedgerDeleteParentTeardown && reason != RlmLedgerDeleteRevoked && reason != RlmLedgerDeleteGC {
		return fmt.Errorf("invalid RLM ledger delete reason %q", reason)
	}
	return l.Append(map[string]any{"op": "delete", "at": NowISO(), "childId": childID, "child": childFile, "reason": string(reason)})
}

func (l *RLMChildLedger) AppendDeleteWithUsage(childID, childFile string, reason RlmLedgerDeleteReason, usage *SessionUsageSummary, byModel []ModelUsageSummary) error {
	if reason != RlmLedgerDeleteUser && reason != RlmLedgerDeleteParentTeardown && reason != RlmLedgerDeleteRevoked && reason != RlmLedgerDeleteGC {
		return fmt.Errorf("invalid RLM ledger delete reason %q", reason)
	}
	var snapshot any
	if usage != nil && usage.Cost >= 0 && !math.Signbit(usage.Cost) && !math.IsNaN(usage.Cost) && !math.IsInf(usage.Cost, 0) {
		payload, err := json.Marshal(usage)
		if err != nil {
			return err
		}
		var fields map[string]any
		if err := json.Unmarshal(payload, &fields); err != nil {
			return err
		}
		if byModel != nil {
			fields["byModel"] = byModel
		}
		snapshot = fields
	}
	record := map[string]any{"op": "delete", "at": NowISO(), "childId": childID, "child": childFile, "reason": string(reason)}
	if snapshot != nil {
		record["usage"] = snapshot
	}
	return l.Append(record)
}

func (l *RLMChildLedger) TombstoneChildPathWithUsage(path string, reason RlmLedgerDeleteReason, usage *SessionUsageSummary, byModel []ModelUsageSummary) (int, error) {
	edges, _, err := l.Read()
	if err != nil {
		return 0, err
	}
	canonical := CanonicalSessionPath(path)
	count := 0
	for _, edge := range edges {
		if CanonicalSessionPath(edge.Child) != canonical {
			continue
		}
		if err := l.AppendDeleteWithUsage(edge.ChildID, edge.Child, reason, usage, byModel); err != nil {
			return count, err
		}
		if usage != nil {
			count++
		}
	}
	return count, nil
}

func addDeletedUsage(a, b SessionUsageSummary) SessionUsageSummary {
	a.InputTokens = saturatingAdd(a.InputTokens, b.InputTokens)
	a.OutputTokens = saturatingAdd(a.OutputTokens, b.OutputTokens)
	a.Cost += b.Cost
	switch {
	case a.CostBreakdown == nil && b.CostBreakdown != nil:
		copy := *b.CostBreakdown
		a.CostBreakdown = &copy
	case a.CostBreakdown != nil && b.CostBreakdown != nil:
		copy := *a.CostBreakdown
		copy.Input += b.CostBreakdown.Input
		copy.Output += b.CostBreakdown.Output
		copy.CacheRead += b.CostBreakdown.CacheRead
		copy.CacheWrite += b.CostBreakdown.CacheWrite
		copy.Total += b.CostBreakdown.Total
		a.CostBreakdown = &copy
	}
	return a
}

// DeletedDescendantUsageByParent bills deleted RLM descendants once, folding nested tombstones.
func (l *RLMChildLedger) DeletedDescendantUsageByParent() (map[string]SessionUsageSummary, error) {
	edges, _, err := l.Read()
	if err != nil {
		return nil, err
	}
	livePaths := make(map[string]struct{})
	for _, edge := range edges {
		if !edge.Deleted {
			livePaths[CanonicalSessionPath(edge.Child)] = struct{}{}
		}
	}
	claimed := make(map[string]struct{})
	childrenByParent := make(map[string][]string)
	edgeByPath := make(map[string]ReplayLedgerEdge)
	for _, edge := range edges {
		if !edge.Deleted {
			continue
		}
		child := CanonicalSessionPath(edge.Child)
		if _, live := livePaths[child]; live {
			continue
		}
		if _, alreadyClaimed := claimed[child]; alreadyClaimed {
			continue
		}
		if info, statErr := os.Stat(child); statErr == nil && info.Mode().IsRegular() && filepath.Dir(child) == CanonicalSessionPath(l.sessionsDir) {
			continue
		}
		claimed[child] = struct{}{}
		parent := CanonicalSessionPath(edge.Parent)
		childrenByParent[parent] = append(childrenByParent[parent], child)
		edgeByPath[child] = edge
	}
	contribution := make(map[string]SessionUsageSummary)
	onStack := make(map[string]struct{})
	for _, children := range childrenByParent {
		for _, root := range children {
			if _, done := contribution[root]; done {
				continue
			}
			stack := []string{root}
			onStack[root] = struct{}{}
			for len(stack) > 0 {
				current := stack[len(stack)-1]
				if _, done := contribution[current]; done {
					stack = stack[:len(stack)-1]
					delete(onStack, current)
					continue
				}
				var pending []string
				for _, child := range childrenByParent[current] {
					if _, done := contribution[child]; done {
						continue
					}
					if _, visiting := onStack[child]; !visiting {
						pending = append(pending, child)
					}
				}
				if len(pending) > 0 {
					for _, child := range pending {
						onStack[child] = struct{}{}
						stack = append(stack, child)
					}
					continue
				}
				usage := SessionUsageSummary{}
				edge := edgeByPath[current]
				if edge.Usage != nil {
					usage = *edge.Usage
				} else if info, ok := ReadSessionInfo(current); ok && info.Usage != nil {
					usage = *info.Usage
				}
				for _, child := range childrenByParent[current] {
					if folded, ok := contribution[child]; ok {
						usage = addDeletedUsage(usage, folded)
					}
				}
				contribution[current] = usage
			}
		}
	}
	bucket := make(map[string]SessionUsageSummary)
	for parent, children := range childrenByParent {
		for _, child := range children {
			usage := contribution[child]
			if usage.InputTokens == 0 && usage.OutputTokens == 0 && usage.Cost <= 0 {
				continue
			}
			bucket[parent] = addDeletedUsage(bucket[parent], usage)
		}
	}
	return bucket, nil
}
