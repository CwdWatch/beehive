package core

import (
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"weak"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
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
func (r *TurnBoundaryRequests) registerLive(h *HostRequestHandlers, name string, fn func(*TurnBoundaryRequests, HostRequestPayload) (json.RawMessage, error)) {
	ref := weak.Make(r)
	h.Register(name, func(payload HostRequestPayload) (json.RawMessage, error) {
		requests := ref.Value()
		if requests == nil {
			return nil, fmt.Errorf("the session ended before the request could be served")
		}
		return fn(requests, payload)
	})
}

func (r *TurnBoundaryRequests) RegisterCompactHandlers(h *HostRequestHandlers, keepRecentTokens uint64) {
	r.registerLive(h, "compact.status", func(r *TurnBoundaryRequests, _ HostRequestPayload) (json.RawMessage, error) {
		var usage *ContextUsage
		if runtime := r.Bound(); runtime != nil {
			usage = ContextUsageForEntries(runtime.Session.RetainedEntries(), runtime.ContextWindow)
		}
		var tokens, window, percent any
		if usage != nil {
			tokens, window, percent = usage.Tokens, usage.ContextWindow, usage.Percent
		}
		return json.Marshal(map[string]any{"tokens": tokens, "context_window": window, "percent": percent, "scheduled": r.CompactionScheduled()})
	})
	r.registerLive(h, "compact.run", func(r *TurnBoundaryRequests, payload HostRequestPayload) (json.RawMessage, error) {
		var data map[string]json.RawMessage
		if err := json.Unmarshal(payload.Data, &data); err != nil {
			return nil, err
		}
		instructions, err := optionalString(data, "instructions")
		if err != nil {
			return nil, err
		}
		runtime := r.Bound()
		if runtime == nil || !runtime.Agent.State().IsStreaming {
			return json.Marshal(map[string]any{"scheduled": false, "reason": "no active turn; compaction can only be requested while a turn is running"})
		}
		if reason := compactionRequestSkipReason(runtime.Session.RetainedEntries(), keepRecentTokens); reason != "" {
			return json.Marshal(map[string]any{"scheduled": false, "reason": reason})
		}
		r.ScheduleCompaction(instructions)
		return json.Marshal(map[string]any{"scheduled": true, "note": "Compaction runs when the current turn ends; you resume automatically afterwards. Continue working normally."})
	})
}

func (r *TurnBoundaryRequests) RegisterRefineHandlers(h *HostRequestHandlers) {
	r.registerLive(h, "refine.status", func(r *TurnBoundaryRequests, _ HostRequestPayload) (json.RawMessage, error) {
		r.mu.RLock()
		flight := r.refinementsInFlight
		r.mu.RUnlock()
		inFlight := flight != nil && flight.Load() > 0
		return json.Marshal(map[string]bool{"pending": r.RefinePending(), "in_flight": inFlight})
	})
	r.registerLive(h, "refine.run", func(r *TurnBoundaryRequests, payload HostRequestPayload) (json.RawMessage, error) {
		var data map[string]json.RawMessage
		if err := json.Unmarshal(payload.Data, &data); err != nil {
			return nil, err
		}
		instructions, err := optionalString(data, "instructions")
		if err != nil {
			return nil, err
		}
		boolField := func(key string) (*bool, error) {
			raw, ok := data[key]
			if !ok || string(raw) == "null" {
				return nil, nil
			}
			var v bool
			if err := json.Unmarshal(raw, &v); err != nil {
				return nil, fmt.Errorf("refine.run %s must be a boolean when provided", key)
			}
			return &v, nil
		}
		global, err := boolField("global")
		if err != nil {
			return nil, err
		}
		group, err := boolField("group")
		if err != nil {
			return nil, err
		}
		if global != nil && *global && group != nil && *group {
			return nil, fmt.Errorf("refine.run takes one scope: group_ and global_ are exclusive")
		}
		runtime := r.Bound()
		if runtime == nil || !runtime.Agent.State().IsStreaming {
			return json.Marshal(map[string]any{"scheduled": false, "reason": "no active turn; refine can only be requested while a turn is running"})
		}
		r.refineMu.Lock()
		defer r.refineMu.Unlock()
		current := r.refine
		pending := PendingRefine{Instructions: instructions}
		if current != nil {
			if pending.Instructions == nil {
				pending.Instructions = current.Instructions
			}
			pending.Global = current.Global
			pending.Group = current.Group
		}
		if global != nil {
			pending.Global = *global
			if *global {
				pending.Group = false
			}
		}
		if group != nil {
			pending.Group = *group
			if *group {
				pending.Global = false
			}
		}
		r.refine = &pending
		return json.Marshal(map[string]any{"scheduled": true, "note": "Refinement runs when the current turn ends; applied edits are appended to your context as a refinement notice and you resume automatically. Continue working normally."})
	})
}

func compactionRequestSkipReason(entries []types.FileEntry, keepRecentTokens uint64) string {
	_, err := PrepareCompaction(entries, keepRecentTokens)
	if err == nil {
		return ""
	}
	if skip, ok := err.(CompactSkip); ok {
		return skip.RequestReason()
	}
	return err.Error()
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
