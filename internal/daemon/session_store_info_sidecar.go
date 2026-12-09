package daemon

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Version 9 invalidates folds that accepted case-insensitive usage keys.
const sessionInfoSidecarVersion = 14

type sessionInfoSidecar struct {
	Version uint32                  `json:"version"`
	State   sessionInfoSidecarState `json:"state"`
}
type sessionInfoSidecarState struct {
	Generation  sessionInfoSidecarGeneration `json:"generation"`
	Offset      int64                        `json:"offset"`
	Tail        []byte                       `json:"tail"`
	Accumulator sessionInfoAccumulatorWire   `json:"acc"`
}
type sessionInfoSidecarGeneration struct {
	Size       int64  `json:"size"`
	ModTime    int64  `json:"modifiedNs"`
	ChangeTime int64  `json:"changedNs"`
	Device     uint64 `json:"device"`
	Inode      uint64 `json:"inode"`
}

func sidecarGeneration(g sessionInfoGeneration) (sessionInfoSidecarGeneration, bool) {
	dev, ino, ok := fileDeviceInode(g.file)
	if !ok {
		return sessionInfoSidecarGeneration{}, false
	}
	return sessionInfoSidecarGeneration{
		Size: g.file.Size(), ModTime: g.file.ModTime().UnixNano(), ChangeTime: g.changeTime,
		Device: dev, Inode: ino,
	}, true
}

type sessionInfoAccumulatorWire struct {
	Info          sessionInfoWire       `json:"info"`
	LastActivity  uint64                `json:"lastActivityMs"`
	UsageRows     []sessionUsageRowWire `json:"usageRows"`
	AttributedIDs []string              `json:"attributedIds"`
	Attributed    usageWire             `json:"attributed"`
	Billed        usageWire             `json:"billed"`
}
type sessionInfoWire struct {
	Path                   string                   `json:"path"`
	ID                     string                   `json:"id"`
	CWD                    string                   `json:"cwd"`
	Name                   *string                  `json:"name,omitempty"`
	State                  *string                  `json:"state,omitempty"`
	Model                  *[2]string               `json:"model,omitempty"`
	ThinkingLevel          *string                  `json:"thinkingLevel,omitempty"`
	AutoCompactionEnabled  *bool                    `json:"autoCompactionEnabled,omitempty"`
	ScopedModels           json.RawMessage          `json:"scopedModels,omitempty"`
	ParentSessionPath      *string                  `json:"parentSessionPath,omitempty"`
	RLMDepth               uint32                   `json:"rlmDepth"`
	Created                string                   `json:"created"`
	Modified               string                   `json:"modified"`
	MessageCount           int                      `json:"messageCount"`
	FirstMessage           string                   `json:"firstMessage"`
	Usage                  *sessionUsageSummaryWire `json:"usage,omitempty"`
	DeletedDescendantUsage *sessionUsageSummaryWire `json:"deletedDescendantUsage,omitempty"`
}
type sessionUsageSummaryWire struct {
	InputTokens   uint64         `json:"inputTokens"`
	OutputTokens  uint64         `json:"outputTokens"`
	Cost          float64        `json:"cost"`
	CostBreakdown *usageCostWire `json:"costBreakdown,omitempty"`
}
type sessionUsageRowWire struct {
	ID    string    `json:"id"`
	Usage usageWire `json:"usage"`
}
type usageWire struct {
	Input       uint64        `json:"input"`
	Output      uint64        `json:"output"`
	CacheRead   uint64        `json:"cacheRead"`
	CacheWrite  uint64        `json:"cacheWrite"`
	TotalTokens uint64        `json:"totalTokens"`
	Cost        usageCostWire `json:"cost"`
}

func (u *usageWire) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	cost, ok := fields["cost"]
	if !ok || bytes.Equal(bytes.TrimSpace(cost), []byte("null")) {
		return errors.New("sidecar usage missing cost")
	}
	type usageWireValue usageWire
	var value usageWireValue
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*u = usageWire(value)
	return nil
}

type usageCostWire struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cacheRead"`
	CacheWrite float64 `json:"cacheWrite"`
	Total      float64 `json:"total"`
}

func sessionInfoSidecarPath(path string) string {
	ext := filepath.Ext(path)
	return strings.TrimSuffix(path, ext) + ".info-cache.json"
}

// PersistInfoSidecar atomically writes the latest certified info scan state.
// A failed write leaves the in-memory state untouched and the next scan cold.
func PersistInfoSidecar(path string) {
	persistInfoSidecar(path)
}

func persistInfoSidecar(path string) {
	sessionInfoCache.Lock()
	cached := sessionInfoCache.states[path]
	if cached == nil {
		sessionInfoCache.Unlock()
		return
	}
	state := cached.cloneForResume()
	sessionInfoCache.Unlock()
	wire, err := marshalSessionInfoSidecar(state)
	if err != nil {
		return
	}
	target := sessionInfoSidecarPath(path)
	temp, err := os.CreateTemp(filepath.Dir(target), filepath.Base(target)+"-*.tmp")
	if err != nil {
		return
	}
	tempPath := temp.Name()
	ok := false
	defer func() {
		temp.Close()
		if !ok {
			_ = os.Remove(tempPath)
		}
	}()
	if err = temp.Chmod(0600); err != nil {
		return
	}
	writer := bufio.NewWriter(temp)
	if _, err = writer.Write(wire); err != nil {
		return
	}
	if err = writer.Flush(); err != nil {
		return
	}
	if err = temp.Sync(); err != nil {
		return
	}
	if err = temp.Close(); err != nil {
		return
	}
	if err = os.Rename(tempPath, target); err != nil {
		return
	}
	ok = true
}

// LoadInfoSidecar restores a cache state only when it certifies the exact current
// file generation and its consumed-prefix tail still matches.
func LoadInfoSidecar(path string) bool {
	data, err := os.ReadFile(sessionInfoSidecarPath(path))
	if err != nil {
		return false
	}
	var sidecar sessionInfoSidecar
	if json.Unmarshal(data, &sidecar) != nil || sidecar.Version != sessionInfoSidecarVersion {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	generation, ok := generationOf(file)
	if !ok {
		return false
	}
	current, ok := sidecarGeneration(generation)
	state := sidecar.State
	if !ok || current != state.Generation {
		return false
	}
	if state.Offset < int64(len(state.Tail)) || state.Offset > generation.file.Size() {
		return false
	}
	if len(state.Tail) > 0 {
		actual := make([]byte, len(state.Tail))
		if _, err = file.ReadAt(actual, state.Offset-int64(len(actual))); err != nil || !bytes.Equal(actual, state.Tail) {
			return false
		}
	}
	cached := &cachedSessionInfo{generation: generation, offset: state.Offset, tail: append([]byte(nil), state.Tail...), acc: sessionInfoAccumulatorFromWire(state.Accumulator)}
	info := finishSessionInfo(cached.acc)
	cached.info = &info
	storeSessionInfo(path, cached)
	return true
}

func marshalSessionInfoSidecar(c *cachedSessionInfo) ([]byte, error) {
	generation, ok := sidecarGeneration(c.generation)
	if !ok {
		return nil, errors.New("session file identity is unavailable")
	}
	state := sessionInfoSidecarState{Generation: generation, Offset: c.offset, Tail: append([]byte(nil), c.tail...), Accumulator: sessionInfoAccumulatorToWire(c.acc)}
	return json.Marshal(sessionInfoSidecar{Version: sessionInfoSidecarVersion, State: state})
}

func sessionInfoAccumulatorToWire(a sessionInfoAccumulator) sessionInfoAccumulatorWire {
	rows := make([]sessionUsageRowWire, len(a.usageRows))
	for i, row := range a.usageRows {
		rows[i] = sessionUsageRowWire{ID: row.id, Usage: usageToWire(row.usage)}
	}
	ids := make([]string, 0, len(a.attributedIDs))
	for id := range a.attributedIDs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return sessionInfoAccumulatorWire{Info: sessionInfoToWire(a.info), LastActivity: a.lastActivity, UsageRows: rows, AttributedIDs: ids, Attributed: usageToWire(a.attributed), Billed: usageToWire(a.billed)}
}
func sessionInfoAccumulatorFromWire(w sessionInfoAccumulatorWire) sessionInfoAccumulator {
	a := sessionInfoAccumulator{info: sessionInfoFromWire(w.Info), lastActivity: w.LastActivity, usageIndex: make(map[string]int, len(w.UsageRows)), attributedIDs: make(map[string]struct{}, len(w.AttributedIDs)), attributed: usageFromWire(w.Attributed), billed: usageFromWire(w.Billed)}
	for _, row := range w.UsageRows {
		a.usageIndex[row.ID] = len(a.usageRows)
		a.usageRows = append(a.usageRows, sessionUsageRow{id: row.ID, usage: usageFromWire(row.Usage)})
	}
	for _, id := range w.AttributedIDs {
		a.attributedIDs[id] = struct{}{}
	}
	return a
}
func sessionInfoToWire(i SessionInfo) sessionInfoWire {
	return sessionInfoWire{Path: i.Path, ID: i.ID, CWD: i.Cwd, Name: i.Name, State: i.State, Model: i.Model, ThinkingLevel: i.ThinkingLevel, AutoCompactionEnabled: i.AutoCompactionEnabled, ScopedModels: i.ScopedModels, ParentSessionPath: i.ParentSessionPath, RLMDepth: i.RLMDepth, Created: i.Created, Modified: i.Modified, MessageCount: i.MessageCount, FirstMessage: i.FirstMessage, Usage: summaryToWire(i.Usage), DeletedDescendantUsage: summaryToWire(i.DeletedDescendantUsage)}
}
func sessionInfoFromWire(i sessionInfoWire) SessionInfo {
	return SessionInfo{Path: i.Path, ID: i.ID, Cwd: i.CWD, Name: i.Name, State: i.State, Model: i.Model, ThinkingLevel: i.ThinkingLevel, AutoCompactionEnabled: i.AutoCompactionEnabled, ScopedModels: i.ScopedModels, ParentSessionPath: i.ParentSessionPath, RLMDepth: i.RLMDepth, Created: i.Created, Modified: i.Modified, MessageCount: i.MessageCount, FirstMessage: i.FirstMessage, Usage: summaryFromWire(i.Usage), DeletedDescendantUsage: summaryFromWire(i.DeletedDescendantUsage)}
}
func summaryToWire(s *SessionUsageSummary) *sessionUsageSummaryWire {
	if s == nil {
		return nil
	}
	var cost *usageCostWire
	if s.CostBreakdown != nil {
		cost = &usageCostWire{Input: s.CostBreakdown.Input, Output: s.CostBreakdown.Output, CacheRead: s.CostBreakdown.CacheRead, CacheWrite: s.CostBreakdown.CacheWrite, Total: s.CostBreakdown.Total}
	}
	return &sessionUsageSummaryWire{InputTokens: s.InputTokens, OutputTokens: s.OutputTokens, Cost: s.Cost, CostBreakdown: cost}
}
func summaryFromWire(s *sessionUsageSummaryWire) *SessionUsageSummary {
	if s == nil {
		return nil
	}
	var cost *UsageCost
	if s.CostBreakdown != nil {
		cost = &UsageCost{Input: s.CostBreakdown.Input, Output: s.CostBreakdown.Output, CacheRead: s.CostBreakdown.CacheRead, CacheWrite: s.CostBreakdown.CacheWrite, Total: s.CostBreakdown.Total}
	}
	return &SessionUsageSummary{InputTokens: s.InputTokens, OutputTokens: s.OutputTokens, Cost: s.Cost, CostBreakdown: cost}
}
func usageToWire(u Usage) usageWire {
	return usageWire{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, TotalTokens: u.TotalTokens, Cost: usageCostWire{Input: u.Cost.Input, Output: u.Cost.Output, CacheRead: u.Cost.CacheRead, CacheWrite: u.Cost.CacheWrite, Total: u.Cost.Total}}
}
func usageFromWire(u usageWire) Usage {
	return Usage{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, TotalTokens: u.TotalTokens, Cost: UsageCost{Input: u.Cost.Input, Output: u.Cost.Output, CacheRead: u.Cost.CacheRead, CacheWrite: u.Cost.CacheWrite, Total: u.Cost.Total}}
}
