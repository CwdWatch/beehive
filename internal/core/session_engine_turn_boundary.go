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
	ref := weak.Make(r)
	h.Register("model.info", func(HostRequestPayload) (json.RawMessage, error) {
		current := info
		if requests := ref.Value(); requests != nil {
			if v := requests.Bound(); v != nil {
				current = v.ModelInfo
			}
		}
		return json.Marshal(map[string]any{"id": current.ID, "provider": current.Provider, "input": current.Input})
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
		r.mu.RLock()
		settings := r.refinementSettings
		r.mu.RUnlock()
		if !RefinementEnabled(settings) {
			return json.Marshal(map[string]any{"scheduled": false, "reason": "Harness refinements are disabled in /settings"})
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

func (r *TurnBoundaryRequests) SetRefinementSettings(settings *SettingsManager) {
	r.mu.Lock()
	r.refinementSettings = settings
	r.mu.Unlock()
}

func (e *SessionEngine) ConsumePendingCompaction(model types.Model, apiKey *string, abort *agent.AbortSignal) (*CompactOutcome, error) {
	pending := e.TurnBoundary.TakeCompaction()
	if pending == nil {
		return nil, nil
	}
	outcome, err := e.Session.Compact(pending.Instructions, model, apiKey, abort)
	return &outcome, err
}

func (e *SessionEngine) StartPendingRefinement(model types.Model, apiKey *string) <-chan refinementTaskResult {
	pending := e.TurnBoundary.TakeRefine()
	if pending == nil {
		return nil
	}
	return e.Session.startRefinement(RefineOptions{Global: pending.Global, Group: pending.Group, Instructions: pending.Instructions, RollbackID: nil}, RefinementSelf, model, apiKey)
}

func messageValue(entry types.FileEntry) json.RawMessage {
	if entry.Type != "message" {
		return nil
	}
	return entry.Fields.Values["message"]
}

func ContextUsageForEntries(entries []types.FileEntry, window *uint64) *ContextUsage {
	if window == nil || *window == 0 {
		return nil
	}
	compacted := false
	for _, entry := range entries {
		if entry.Type == "compaction" {
			compacted = true
		}
	}
	if compacted {
		lastCompaction := -1
		for i, entry := range entries {
			if entry.Type == "compaction" {
				lastCompaction = i
			}
		}
		usable := false
		for _, entry := range entries[lastCompaction+1:] {
			if raw := messageValue(entry); raw != nil {
				usage := types.ValidAssistantUsage(raw)
				if usage != nil && types.CalculateContextTokens(usage) > 0 {
					usable = true
					break
				}
			}
		}
		if !usable {
			return &ContextUsage{ContextWindow: *window}
		}
	}
	messages := make([]AgentMessage, 0, len(entries))
	for _, entry := range entries {
		if message := messageFromEntry(entry); message != nil {
			messages = append(messages, message.Loop)
		}
	}
	tokens := EstimateContextTokens(messages).Tokens
	percent := float64(tokens) / float64(*window) * 100
	return &ContextUsage{Tokens: &tokens, ContextWindow: *window, Percent: &percent}
}
