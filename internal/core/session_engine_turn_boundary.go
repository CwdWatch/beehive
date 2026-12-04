package core

import (
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
	"sync"
	"sync/atomic"
)

type PendingCompaction struct{ Instructions *string }
type PendingRefine struct {
	Instructions *string
	Global       bool
	Group        bool
}
type ModelInfo struct {
	ID       string
	Provider string
	Input    []types.ModelInput
}
type TurnBoundaryRuntime struct {
	Agent         *Agent
	Session       *SessionManager
	ContextWindow *uint64
	ModelInfo     ModelInfo
}
type ContextUsage struct {
	Tokens        *uint64
	ContextWindow uint64
	Percent       *float64
}
type TurnBoundaryRequests struct {
	mu                  sync.RWMutex
	runtime             *TurnBoundaryRuntime
	compactionMu        sync.Mutex
	compaction          *PendingCompaction
	refineMu            sync.Mutex
	refine              *PendingRefine
	refinementsInFlight *atomic.Uint64
	refinementSettings  *SettingsManager
}

func NewTurnBoundaryRequests() *TurnBoundaryRequests { return &TurnBoundaryRequests{} }
func (r *TurnBoundaryRequests) Bind(v TurnBoundaryRuntime) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runtime == nil {
		x := v
		r.runtime = &x
	}
}
func (r *TurnBoundaryRequests) Bound() *TurnBoundaryRuntime {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.runtime
}
func (r *TurnBoundaryRequests) BindRefinementsInFlight(v *atomic.Uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.refinementsInFlight == nil {
		r.refinementsInFlight = v
	}
}
func (r *TurnBoundaryRequests) RebindModelFacts(info ModelInfo, window *uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runtime != nil {
		x := *r.runtime
		x.ModelInfo = info
		x.ContextWindow = window
		r.runtime = &x
	}
}
func (r *TurnBoundaryRequests) TakeCompaction() *PendingCompaction {
	r.compactionMu.Lock()
	defer r.compactionMu.Unlock()
	v := r.compaction
	r.compaction = nil
	return v
}
func (r *TurnBoundaryRequests) ScheduleCompaction(instructions *string) {
	r.compactionMu.Lock()
	defer r.compactionMu.Unlock()
	if instructions == nil && r.compaction != nil {
		instructions = r.compaction.Instructions
	}
	r.compaction = &PendingCompaction{Instructions: instructions}
}
func (r *TurnBoundaryRequests) CompactionScheduled() bool {
	r.compactionMu.Lock()
	defer r.compactionMu.Unlock()
	return r.compaction != nil
}
func (r *TurnBoundaryRequests) ScheduledCompaction() *PendingCompaction {
	r.compactionMu.Lock()
	defer r.compactionMu.Unlock()
	if r.compaction == nil {
		return nil
	}
	x := *r.compaction
	return &x
}
func (r *TurnBoundaryRequests) TakeRefine() *PendingRefine {
	r.refineMu.Lock()
	defer r.refineMu.Unlock()
	v := r.refine
	r.refine = nil
	return v
}
func (r *TurnBoundaryRequests) ScheduleRefine(v PendingRefine) {
	r.refineMu.Lock()
	defer r.refineMu.Unlock()
	x := v
	r.refine = &x
}
func (r *TurnBoundaryRequests) ClearPending() {
	r.compactionMu.Lock()
	r.compaction = nil
	r.compactionMu.Unlock()
	r.refineMu.Lock()
	r.refine = nil
	r.refineMu.Unlock()
}
func (r *TurnBoundaryRequests) RefinePending() bool {
	r.refineMu.Lock()
	defer r.refineMu.Unlock()
	return r.refine != nil
}
func (r *TurnBoundaryRequests) RegisterModelInfoHandler(h *HostRequestHandlers, info ModelInfo) {
	h.Register("model.info", func(HostRequestPayload) (json.RawMessage, error) {
		if v := r.Bound(); v != nil {
			info = v.ModelInfo
		}
		return json.Marshal(map[string]any{"id": info.ID, "provider": info.Provider, "input": info.Input})
	})
}
func optionalString(data map[string]json.RawMessage, key string) (*string, error) {
	raw, ok := data[key]
	if !ok || string(raw) == "null" {
		return nil, nil
	}
	var s string
	if e := json.Unmarshal(raw, &s); e != nil {
		return nil, fmt.Errorf("%s must be a string when provided", key)
	}
	return &s, nil
}
func ContextUsageForEntries(entries []types.FileEntry, window *uint64) *ContextUsage {
	if window == nil || *window == 0 {
		return nil
	}
	var tokens uint64
	for _, e := range entries {
		if e.Type != "message" {
			continue
		}
		raw, ok := e.Fields.Values["message"]
		if !ok {
			continue
		}
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		b, _ := json.Marshal(m)
		tokens += uint64((len(b) + 3) / 4)
	}
	p := float64(tokens) / float64(*window) * 100
	return &ContextUsage{Tokens: &tokens, ContextWindow: *window, Percent: &p}
}
