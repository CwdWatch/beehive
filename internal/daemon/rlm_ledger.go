package daemon

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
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
	RunID   string `json:"runId"`
	SpecID  string `json:"specId"`
	StateID string `json:"stateId"`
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
	mu                       sync.Mutex
	seedMu                   sync.Mutex
	seedAttempted            bool
	cacheMu                  sync.Mutex
	cacheInfo                os.FileInfo
	cacheEdges               []ReplayLedgerEdge
	cacheErrors              []error
	deletedCacheKey          string
	deletedCache             map[string][]DeletedChildUsage
	deletedCacheValid        bool
	artifactIndex            map[string]string
	artifactDirectories      map[string]os.FileInfo
	artifactDirectoryMissing map[string]bool
	artifactIndexReady       bool
	path                     string
	agentDir                 string
	sessionsDir              string
	sessionsDirConfigured    bool
}

func rlmLedgerPath(agentDir, sessionsDir string) string {
	canonicalSessionsDir := CanonicalSessionPath(sessionsDir)
	return filepath.Join(agentDir, RLM_LEDGER_DIR, HashKey(canonicalSessionsDir, 16)+".jsonl")
}

func RlmLedgerPath(agentDir, sessionsDir string) string {
	return rlmLedgerPath(CanonicalSessionPath(agentDir), CanonicalSessionPath(sessionsDir))
}

func NewRLMChildLedger(agentDir, sessionsDir string) *RLMChildLedger {
	canonicalAgentDir := CanonicalSessionPath(agentDir)
	canonicalSessionsDir := CanonicalSessionPath(sessionsDir)
	return &RLMChildLedger{path: rlmLedgerPath(canonicalAgentDir, canonicalSessionsDir), agentDir: canonicalAgentDir, sessionsDir: canonicalSessionsDir, sessionsDirConfigured: sessionsDir != ""}
}

func (l *RLMChildLedger) LedgerPath() string { return l.path }

func (l *RLMChildLedger) Warm() {
	l.seedOnce()
	_, _, _ = l.Read()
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
	path, ok := l.resolveArtifactSessionPath(stem)
	if !ok {
		return "", false
	}
	return CanonicalSessionPath(path), true
}

func sameDirectoryIdentity(before os.FileInfo, wasMissing bool, current os.FileInfo, err error) bool {
	if wasMissing {
		return os.IsNotExist(err)
	}
	return err == nil && before != nil && os.SameFile(before, current) && before.Size() == current.Size() && before.ModTime() == current.ModTime()
}

func (l *RLMChildLedger) resolveArtifactSessionPath(stem string) (string, bool) {
	l.cacheMu.Lock()
	defer l.cacheMu.Unlock()
	if l.artifactIndexReady {
		unchanged := true
		for path, info := range l.artifactDirectories {
			current, err := os.Stat(path)
			if !sameDirectoryIdentity(info, false, current, err) {
				unchanged = false
				break
			}
		}
		if unchanged {
			for path := range l.artifactDirectoryMissing {
				current, err := os.Stat(path)
				if !sameDirectoryIdentity(nil, true, current, err) {
					unchanged = false
					break
				}
			}
		}
		if !unchanged {
			l.artifactIndexReady = false
		}
	}
	if !l.artifactIndexReady {
		l.artifactIndex = map[string]string{}
		l.artifactDirectories = map[string]os.FileInfo{}
		l.artifactDirectoryMissing = map[string]bool{}
		root := filepath.Join(l.agentDir, RlmSessionArtifactsDir)
		dirs := []string{root}
		parents, err := os.ReadDir(root)
		if err == nil {
			for _, parent := range parents {
				if !parent.IsDir() {
					continue
				}
				parentPath := filepath.Join(root, parent.Name())
				dirs = append(dirs, parentPath)
				subs, readErr := os.ReadDir(parentPath)
				if readErr != nil {
					continue
				}
				for _, sub := range subs {
					if !sub.IsDir() {
						continue
					}
					subPath := filepath.Join(parentPath, sub.Name())
					dirs = append(dirs, subPath)
					files, filesErr := os.ReadDir(subPath)
					if filesErr != nil {
						continue
					}
					for _, file := range files {
						path := filepath.Join(subPath, file.Name())
						if !file.IsDir() && filepath.Ext(path) == ".jsonl" {
							l.artifactIndex[strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))] = path
						}
					}
				}
			}
		}
		for _, dir := range dirs {
			info, statErr := os.Stat(dir)
			if statErr == nil {
				l.artifactDirectories[dir] = info
			} else if os.IsNotExist(statErr) {
				l.artifactDirectoryMissing[dir] = true
			}
		}
		l.artifactIndexReady = true
	}
	path, ok := l.artifactIndex[stem]
	if !ok {
		return "", false
	}
	info, err := os.Stat(path)
	return path, err == nil && info.Mode().IsRegular()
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
		childInfo, childErr := os.Stat(edge.Child)
		parentInfo, parentErr := os.Stat(edge.Parent)
		if childErr == nil && parentErr == nil && childInfo.Mode().IsRegular() && parentInfo.Mode().IsRegular() {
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
	parentRows := make(map[string][]int)
	for i, row := range rows {
		if row.Deleted {
			continue
		}
		id := strings.TrimSuffix(filepath.Base(row.Parent), filepath.Ext(row.Parent))
		if id != "" {
			parentRows[id] = append(parentRows[id], i)
		}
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
		current := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		ids := []string{strings.TrimSuffix(filepath.Base(current.canonical), filepath.Ext(current.canonical))}
		reachedID := strings.TrimSuffix(filepath.Base(current.reachedBy), filepath.Ext(current.reachedBy))
		if reachedID != "" && reachedID != ids[0] {
			ids = append(ids, reachedID)
		}
		candidateRows := make([]int, 0)
		seenRows := make(map[int]struct{})
		for _, id := range ids {
			for _, index := range parentRows[id] {
				if _, seen := seenRows[index]; !seen {
					seenRows[index] = struct{}{}
					candidateRows = append(candidateRows, index)
				}
			}
		}
		sort.Ints(candidateRows)
		for _, index := range candidateRows {
			row := rows[index]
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
			edges = append(edges, RlmLedgerEdge{ChildID: row.ChildID, Parent: current.canonical, Child: child, Depth: row.Depth, Name: row.Name, Factory: row.Factory})
			queue = append(queue, node{canonical: child, reachedBy: row.Child})
		}
	}
	return edges, nil
}

// Append writes one v1 record as a single O_APPEND write.
func (l *RLMChildLedger) Append(record map[string]any) error {
	return l.appendRecord(record, record)
}

func (l *RLMChildLedger) appendRecord(record map[string]any, wire any) error {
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
		if spawn, ok := wire.(*spawnLedgerRecord); ok {
			spawn.Parent, spawn.Child = record["parent"].(string), canonicalChild
		}
	}
	payload, err := json.Marshal(wire)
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
		header = append(header, '\n')
		headerN, headerErr := f.Write(header)
		if headerErr != nil || headerN != len(header) {
			_ = f.Close()
			if headerErr != nil {
				return headerErr
			}
			return fmt.Errorf("short RLM ledger header append")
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
	l.cacheMu.Lock()
	l.cacheInfo = nil
	l.cacheEdges = nil
	l.cacheErrors = nil
	l.deletedCacheValid = false
	l.deletedCache = nil
	l.cacheMu.Unlock()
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
		item := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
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
func cloneReplayEdges(edges []ReplayLedgerEdge) []ReplayLedgerEdge {
	out := make([]ReplayLedgerEdge, len(edges))
	copy(out, edges)
	for i := range out {
		if edges[i].Factory != nil {
			factory := *edges[i].Factory
			out[i].Factory = &factory
		}
		if edges[i].Usage != nil {
			usage := *edges[i].Usage
			if usage.CostBreakdown != nil {
				cost := *usage.CostBreakdown
				usage.CostBreakdown = &cost
			}
			out[i].Usage = &usage
		}
		out[i].ByModel = slices.Clone(edges[i].ByModel)
	}
	return out
}

func (l *RLMChildLedger) Read() ([]ReplayLedgerEdge, []error, error) {
	l.seedOnce()
	stat, err := os.Stat(l.path)
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	l.cacheMu.Lock()
	if l.cacheInfo != nil && os.SameFile(l.cacheInfo, stat) && l.cacheInfo.Size() == stat.Size() && l.cacheInfo.ModTime() == stat.ModTime() {
		edges, errs := cloneReplayEdges(l.cacheEdges), append([]error(nil), l.cacheErrors...)
		l.cacheMu.Unlock()
		return edges, errs, nil
	}
	l.cacheMu.Unlock()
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
		line := scanner.Bytes()
		if strings.TrimSpace(string(line)) != "" {
			count++
			if count > RLM_LEDGER_MAX_RECORDS {
				return nil, nil, fmt.Errorf("RLM ledger exceeds record limit")
			}
		}
		data = append(data, line...)
		data = append(data, '\n')
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, err
	}
	edges, errs := ReplayLedger(data)
	l.cacheMu.Lock()
	l.cacheInfo = stat
	l.cacheEdges = cloneReplayEdges(edges)
	l.cacheErrors = append([]error(nil), errs...)
	l.cacheMu.Unlock()
	return edges, errs, nil
}

// EdgesWithDeletedChildren returns replayed topology and the deleted usage facts grouped by parent.
func (l *RLMChildLedger) EdgesWithDeletedChildren() ([]RlmLedgerEdge, map[string][]DeletedChildUsage, error) {
	edges, _, err := l.Read()
	if err != nil {
		return nil, nil, err
	}
	out := make([]RlmLedgerEdge, 0, len(edges))
	for _, edge := range edges {
		row := RlmLedgerEdge{ChildID: edge.ChildID, Parent: edge.Parent, Child: edge.Child, Depth: edge.Depth, Name: edge.Name, Factory: edge.Factory}
		if edge.Deleted {
			reason := RlmLedgerDeleteReason(edge.DeleteReason)
			row.Deleted = &reason
			row.DeletedUsage = edge.Usage
			if edge.Usage != nil && edge.ByModel != nil {
				row.DeletedUsageByModel = edge.ByModel
			}
		}
		out = append(out, row)
	}
	deleted, err := l.foldDeletedChildren(edges)
	return out, deleted, err
}

type deletedUsageContribution struct {
	usage      SessionUsageSummary
	byModel    []ModelUsageSummary
	modelKnown bool
}

func mergeDeletedModels(left, right []ModelUsageSummary) []ModelUsageSummary {
	for _, model := range right {
		found := false
		for i := range left {
			if left[i].Provider == model.Provider && left[i].ID == model.ID {
				left[i].Input = saturatingAdd(left[i].Input, model.Input)
				left[i].Output = saturatingAdd(left[i].Output, model.Output)
				left[i].CacheRead = saturatingAdd(left[i].CacheRead, model.CacheRead)
				left[i].CacheWrite = saturatingAdd(left[i].CacheWrite, model.CacheWrite)
				left[i].Cost += model.Cost
				found = true
				break
			}
		}
		if !found {
			left = append(left, model)
		}
	}
	return left
}

func (l *RLMChildLedger) foldDeletedChildren(edges []ReplayLedgerEdge) (map[string][]DeletedChildUsage, error) {
	var key strings.Builder
	ledgerInfo, ledgerErr := os.Stat(l.path)
	if ledgerErr != nil && !os.IsNotExist(ledgerErr) {
		return nil, ledgerErr
	}
	fmt.Fprintf(&key, "ledger|%v\n", ledgerInfo)
	for _, edge := range edges {
		if !edge.Deleted {
			continue
		}
		path := CanonicalSessionPath(edge.Child)
		info, err := os.Stat(path)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		fmt.Fprintf(&key, "%s|%v\n", path, info)
	}
	cacheKey := key.String()
	l.cacheMu.Lock()
	if l.deletedCacheValid && l.deletedCacheKey == cacheKey {
		cached := cloneDeletedChildren(l.deletedCache)
		l.cacheMu.Unlock()
		return cached, nil
	}
	l.cacheMu.Unlock()
	result, err := l.foldDeletedChildrenUncached(edges)
	if err != nil {
		return nil, err
	}
	l.cacheMu.Lock()
	l.deletedCacheKey = cacheKey
	l.deletedCache = cloneDeletedChildren(result)
	l.deletedCacheValid = true
	l.cacheMu.Unlock()
	return result, nil
}

func cloneDeletedChildren(children map[string][]DeletedChildUsage) map[string][]DeletedChildUsage {
	out := make(map[string][]DeletedChildUsage, len(children))
	for parent, rows := range children {
		cloned := make([]DeletedChildUsage, len(rows))
		copy(cloned, rows)
		for i := range cloned {
			if rows[i].Factory != nil {
				factory := *rows[i].Factory
				cloned[i].Factory = &factory
			}
			if rows[i].Usage.CostBreakdown != nil {
				cost := *rows[i].Usage.CostBreakdown
				cloned[i].Usage.CostBreakdown = &cost
			}
			cloned[i].ByModel = slices.Clone(rows[i].ByModel)
		}
		out[parent] = cloned
	}
	return out
}

func (l *RLMChildLedger) foldDeletedChildrenUncached(edges []ReplayLedgerEdge) (map[string][]DeletedChildUsage, error) {
	canonical := CanonicalSessionPath
	live := map[string]bool{}
	for _, edge := range edges {
		if !edge.Deleted {
			live[canonical(edge.Child)] = true
		}
	}
	claimed := map[string]bool{}
	children := map[string][]string{}
	edgeByPath := map[string]ReplayLedgerEdge{}
	for _, edge := range edges {
		if !edge.Deleted {
			continue
		}
		child := canonical(edge.Child)
		if live[child] || claimed[child] {
			continue
		}
		info, err := os.Stat(child)
		if err == nil && info.Mode().IsRegular() && filepath.Dir(child) == CanonicalSessionPath(l.sessionsDir) {
			continue
		}
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		claimed[child] = true
		parent := canonical(edge.Parent)
		children[parent] = append(children[parent], child)
		edgeByPath[child] = edge
	}
	contribution := map[string]deletedUsageContribution{}
	onStack := map[string]bool{}
	for _, roots := range children {
		for _, root := range roots {
			if _, done := contribution[root]; done {
				continue
			}
			stack := []string{root}
			onStack[root] = true
			for len(stack) > 0 {
				current := stack[len(stack)-1]
				if _, done := contribution[current]; done {
					stack = stack[:len(stack)-1]
					delete(onStack, current)
					continue
				}
				pending := []string{}
				for _, child := range children[current] {
					if _, done := contribution[child]; !done && !onStack[child] {
						pending = append(pending, child)
					}
				}
				if len(pending) > 0 {
					for _, child := range pending {
						onStack[child] = true
						stack = append(stack, child)
					}
					continue
				}
				stack = stack[:len(stack)-1]
				delete(onStack, current)
				edge := edgeByPath[current]
				value := deletedUsageContribution{}
				if edge.Usage != nil {
					value.usage = *edge.Usage
					value.byModel = slices.Clone(edge.ByModel)
					value.modelKnown = edge.ByModel != nil
				} else if info, ok := ReadSessionInfo(current); ok && info.Usage != nil {
					value.usage = *info.Usage
				} else {
					value.modelKnown = true
					value.byModel = []ModelUsageSummary{}
				}
				for _, child := range children[current] {
					if folded, ok := contribution[child]; ok {
						value.usage = addDeletedUsage(value.usage, folded.usage)
						if value.modelKnown && folded.modelKnown {
							value.byModel = mergeDeletedModels(value.byModel, folded.byModel)
						} else {
							value.modelKnown = false
							value.byModel = nil
						}
					}
				}
				contribution[current] = value
			}
		}
	}
	result := map[string][]DeletedChildUsage{}
	for parent, paths := range children {
		for _, path := range paths {
			value := contribution[path]
			if value.usage.InputTokens == 0 && value.usage.OutputTokens == 0 && value.usage.Cost <= 0 {
				continue
			}
			edge := edgeByPath[path]
			byModel := []DeletedModelUsage(nil)
			if value.modelKnown {
				byModel = make([]DeletedModelUsage, 0, len(value.byModel))
				for _, model := range value.byModel {
					byModel = append(byModel, DeletedModelUsage{Provider: model.Provider, ID: model.ID, Input: model.Input, Output: model.Output, CacheRead: model.CacheRead, CacheWrite: model.CacheWrite, Cost: model.Cost})
				}
			}
			usage := DeletedSessionUsage{InputTokens: value.usage.InputTokens, OutputTokens: value.usage.OutputTokens, Cost: value.usage.Cost, CostBreakdown: value.usage.CostBreakdown}
			result[parent] = append(result[parent], DeletedChildUsage{ChildID: edge.ChildID, ChildFile: path, Name: edge.Name, Usage: usage, ByModel: byModel, Factory: edge.Factory})
		}
	}
	return result, nil
}

type spawnLedgerRecord struct {
	Version int            `json:"v"`
	Op      string         `json:"op"`
	At      string         `json:"at"`
	ChildID string         `json:"childId"`
	Parent  string         `json:"parent"`
	Child   string         `json:"child"`
	Depth   uint32         `json:"depth"`
	Name    string         `json:"name"`
	Factory *RlmFactoryTag `json:"factory,omitempty"`
}

func (l *RLMChildLedger) AppendSpawn(input RlmSpawnInput) error {
	at := NowISO()
	record := map[string]any{"op": "spawn", "at": at, "childId": input.ChildID, "parent": input.Parent, "child": input.Child, "depth": input.Depth, "name": input.Name}
	wire := &spawnLedgerRecord{Version: 1, Op: "spawn", At: at, ChildID: input.ChildID, Parent: input.Parent, Child: input.Child, Depth: input.Depth, Name: input.Name, Factory: input.Factory}
	return l.appendRecord(record, wire)
}

func (l *RLMChildLedger) AppendRename(childID, childFile, name string) error {
	record := struct {
		Version int    `json:"v"`
		Op      string `json:"op"`
		At      string `json:"at"`
		ChildID string `json:"childId"`
		Child   string `json:"child"`
		Name    string `json:"name"`
	}{Version: 1, Op: "rename", At: NowISO(), ChildID: childID, Child: CanonicalSessionPath(childFile), Name: name}
	return l.appendRecord(map[string]any{}, record)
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

type deleteLedgerRecord struct {
	Version int    `json:"v"`
	Op      string `json:"op"`
	At      string `json:"at"`
	ChildID string `json:"childId"`
	Child   string `json:"child"`
	Reason  string `json:"reason"`
	Usage   any    `json:"usage,omitempty"`
}

func (l *RLMChildLedger) AppendDelete(childID, childFile string, reason RlmLedgerDeleteReason) error {
	if reason != RlmLedgerDeleteUser && reason != RlmLedgerDeleteParentTeardown && reason != RlmLedgerDeleteRevoked && reason != RlmLedgerDeleteGC {
		return fmt.Errorf("invalid RLM ledger delete reason %q", reason)
	}
	record := deleteLedgerRecord{Version: 1, Op: "delete", At: NowISO(), ChildID: childID, Child: CanonicalSessionPath(childFile), Reason: string(reason)}
	return l.appendRecord(map[string]any{}, record)
}

func (l *RLMChildLedger) AppendDeleteWithUsage(childID, childFile string, reason RlmLedgerDeleteReason, usage *SessionUsageSummary, byModel []ModelUsageSummary) error {
	if reason != RlmLedgerDeleteUser && reason != RlmLedgerDeleteParentTeardown && reason != RlmLedgerDeleteRevoked && reason != RlmLedgerDeleteGC {
		return fmt.Errorf("invalid RLM ledger delete reason %q", reason)
	}
	record := deleteLedgerRecord{Version: 1, Op: "delete", At: NowISO(), ChildID: childID, Child: CanonicalSessionPath(childFile), Reason: string(reason)}
	if usage != nil && usage.Cost >= 0 && !math.Signbit(usage.Cost) && !math.IsNaN(usage.Cost) && !math.IsInf(usage.Cost, 0) {
		type modelSnapshot struct {
			Provider   string          `json:"provider"`
			ID         string          `json:"id"`
			Input      uint64          `json:"input"`
			Output     uint64          `json:"output"`
			CacheRead  uint64          `json:"cacheRead"`
			CacheWrite uint64          `json:"cacheWrite"`
			Cost       json.RawMessage `json:"cost"`
		}
		snapshot := struct {
			sessionUsageJSON
			ByModel *[]modelSnapshot `json:"byModel,omitempty"`
		}{sessionUsageJSON: usage.jsonFields()}
		if byModel != nil {
			models := make([]modelSnapshot, 0, len(byModel))
			for _, model := range byModel {
				cost := (SessionUsageSummary{Cost: model.Cost}).jsonFields().Cost
				models = append(models, modelSnapshot{model.Provider, model.ID, model.Input, model.Output, model.CacheRead, model.CacheWrite, cost})
			}
			snapshot.ByModel = &models
		}
		record.Usage = snapshot
	}
	return l.appendRecord(map[string]any{}, record)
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
	children, err := l.foldDeletedChildren(edges)
	if err != nil {
		return nil, err
	}
	result := make(map[string]SessionUsageSummary, len(children))
	for parent, rows := range children {
		total := SessionUsageSummary{}
		for _, row := range rows {
			child := SessionUsageSummary{InputTokens: row.Usage.InputTokens, OutputTokens: row.Usage.OutputTokens, Cost: row.Usage.Cost, CostBreakdown: row.Usage.CostBreakdown}
			total = addDeletedUsage(total, child)
		}
		result[parent] = total
	}
	return result, nil
}
