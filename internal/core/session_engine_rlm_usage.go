package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/csmoke66/beehive/internal/types"
)

// AddAssistantUsage combines every token and cost counter with saturating token sums.
func AddAssistantUsage(total *types.Usage, usage types.Usage) {
	total.Input = saturatingAdd(total.Input, usage.Input)
	total.Output = saturatingAdd(total.Output, usage.Output)
	total.CacheRead = saturatingAdd(total.CacheRead, usage.CacheRead)
	total.CacheWrite = saturatingAdd(total.CacheWrite, usage.CacheWrite)
	total.TotalTokens = saturatingAdd(total.TotalTokens, usage.TotalTokens)
	total.Cost.Input += usage.Cost.Input
	total.Cost.Output += usage.Cost.Output
	total.Cost.CacheRead += usage.Cost.CacheRead
	total.Cost.CacheWrite += usage.Cost.CacheWrite
	total.Cost.Total += usage.Cost.Total
}

// AttributeChildUsage folds child spend without changing the parent's context size.
func AttributeChildUsage(parent *types.Usage, child types.Usage) {
	contextTokens := parent.TotalTokens
	if contextTokens == 0 {
		contextTokens = parent.Input + parent.Output + parent.CacheRead + parent.CacheWrite
	}
	AddAssistantUsage(parent, child)
	parent.TotalTokens = contextTokens
}

// ChildUsageIdentityMatches compares immutable attribution fields, not the advancing aggregate.
func ChildUsageIdentityMatches(payload types.ChildUsageAttributionEntry, targetID string, child types.Usage, origin *types.ChildUsageOrigin) (bool, error) {
	want, err := json.Marshal(child)
	if err != nil {
		return false, err
	}
	got, err := json.Marshal(payload.ChildUsage)
	if err != nil {
		return false, err
	}
	return payload.TargetID == targetID && bytes.Equal(want, got) && sameUsageOrigin(payload.Origin, origin), nil
}

func sameUsageOrigin(left, right *types.ChildUsageOrigin) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

// ChildUsageAppendResult carries the current authoritative aggregate.
type ChildUsageAppendResult struct {
	Usage    types.Usage
	Existing bool
}

// RlmChildUsageStore is the durable transcript boundary for child usage attribution.
type RlmChildUsageStore interface {
	LastAssistant(ctx context.Context) (rowID string, usage types.Usage, found bool, err error)
	AppendAttribution(ctx context.Context, rowID, targetID string, childUsage types.Usage, origin *types.ChildUsageOrigin) (ChildUsageAppendResult, error)
	AppendModelUsage(ctx context.Context, sessionID string, usage ModelUsage) error
	ObserveBilledRows(ctx context.Context, sink func(BilledRow)) error
}

// SessionUsageStore adapts one session transcript to the child-usage store contract.
type SessionUsageStore struct {
	mu        sync.Mutex
	session   *SessionManager
	sessionID string
}

func NewSessionUsageStore(session *SessionManager) *SessionUsageStore {
	return &SessionUsageStore{session: session, sessionID: session.SessionID()}
}

func (s *SessionUsageStore) LastAssistant(ctx context.Context) (string, types.Usage, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", types.Usage{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.session.RetainedEntries()) - 1; i >= 0; i-- {
		if id, usage, ok := lastAssistantRow(s.session.RetainedEntries()[i]); ok {
			return id, usage, true, nil
		}
	}
	return "", types.Usage{}, false, nil
}

func (s *SessionUsageStore) AppendAttribution(ctx context.Context, rowID, targetID string, childUsage types.Usage, origin *types.ChildUsageOrigin) (ChildUsageAppendResult, error) {
	if err := ctx.Err(); err != nil {
		return ChildUsageAppendResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := s.session.RetainedEntries()
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		if entry.ID != rowID {
			continue
		}
		if entry.Type != "child_usage_attributed" {
			return ChildUsageAppendResult{}, errors.New("attribution ID collision")
		}
		encoded, err := json.Marshal(entry.Fields.Values)
		if err != nil {
			return ChildUsageAppendResult{}, err
		}
		var payload types.ChildUsageAttributionEntry
		if err := json.Unmarshal(encoded, &payload); err != nil {
			return ChildUsageAppendResult{}, err
		}
		matches, err := ChildUsageIdentityMatches(payload, targetID, childUsage, origin)
		if err != nil {
			return ChildUsageAppendResult{}, err
		}
		if !matches {
			return ChildUsageAppendResult{}, errors.New("attribution ID collision")
		}
		aggregate, err := targetAssistantUsage(entries, targetID)
		if err != nil {
			return ChildUsageAppendResult{}, err
		}
		return ChildUsageAppendResult{Usage: aggregate, Existing: true}, nil
	}
	aggregate, err := targetAssistantUsage(entries, targetID)
	if err != nil {
		return ChildUsageAppendResult{}, err
	}
	AttributeChildUsage(&aggregate, childUsage)
	if _, err := s.session.AppendChildUsageAttribution(rowID, targetID, childUsage, aggregate, origin); err != nil {
		return ChildUsageAppendResult{}, err
	}
	return ChildUsageAppendResult{Usage: aggregate}, nil
}

func (s *SessionUsageStore) AppendModelUsage(ctx context.Context, sessionID string, usage ModelUsage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session.SessionID() != s.sessionID || sessionID != s.sessionID {
		return errors.New("model usage session changed")
	}
	data, err := json.Marshal(usage)
	if err != nil {
		return err
	}
	_, err = s.session.AppendCustomEntry(ModelUsageCustomType, data)
	return err
}

func (s *SessionUsageStore) ObserveBilledRows(ctx context.Context, sink func(BilledRow)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	s.session.onBilledRow(func(row *BilledRow) {
		if row != nil {
			sink(*row)
		}
	})
	s.mu.Unlock()
	return nil
}

func lastAssistantRow(entry types.FileEntry) (string, types.Usage, bool) {
	if entry.Type != "message" {
		return "", types.Usage{}, false
	}
	raw := entry.Fields.Values["message"]
	var message struct {
		Role  string      `json:"role"`
		Usage types.Usage `json:"usage"`
	}
	if json.Unmarshal(raw, &message) != nil || message.Role != "assistant" {
		return "", types.Usage{}, false
	}
	return entry.ID, message.Usage, true
}

func targetAssistantUsage(entries []types.FileEntry, targetID string) (types.Usage, error) {
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		if entry.ID != targetID {
			continue
		}
		if id, usage, ok := lastAssistantRow(entry); ok && id == targetID {
			return usage, nil
		}
		break
	}
	return types.Usage{}, fmt.Errorf("assistant message entry %s not found", targetID)
}

// RlmChildUsageBatch is one origin-qualified billable portion of a child report.
type RlmChildUsageBatch struct {
	Origin types.ChildUsageOrigin
	Usage  types.Usage
}

// RlmChildUsageReport is a frozen observation; retries preserve its report ID and batches.
type RlmChildUsageReport struct {
	ReportID   string
	RLMChildID string
	Batches    []RlmChildUsageBatch
}

// RlmChildUsageAttributions registers children and durably folds their usage into parent rows.
type RlmChildUsageAttributions struct {
	mu        sync.Mutex
	store     RlmChildUsageStore
	bases     map[string]types.Usage
	children  map[string]string
	telemetry *SessionTelemetry
	forward   *RlmChildUsageAttributions
	fallback  *RlmChildUsageAttributions
}

func NewRlmChildUsageAttributions(store RlmChildUsageStore) *RlmChildUsageAttributions {
	return &RlmChildUsageAttributions{store: store, bases: map[string]types.Usage{}, children: map[string]string{}}
}

func (r *RlmChildUsageAttributions) Store() RlmChildUsageStore { return r.store }

func (r *RlmChildUsageAttributions) SetTelemetry(telemetry *SessionTelemetry) {
	r.mu.Lock()
	r.telemetry = telemetry
	r.mu.Unlock()
}

func (r *RlmChildUsageAttributions) RegisterSpawn(ctx context.Context, childID string) error {
	r.mu.Lock()
	forward := r.forward
	r.mu.Unlock()
	if forward != nil {
		return forward.RegisterSpawn(ctx, childID)
	}
	targetID, usage, found, err := r.store.LastAssistant(ctx)
	if err != nil || !found {
		return err
	}
	r.mu.Lock()
	forward = r.forward
	if forward == nil {
		if _, ok := r.bases[targetID]; !ok {
			r.bases[targetID] = usage
		}
		r.children[childID] = targetID
	}
	r.mu.Unlock()
	if forward != nil {
		return forward.RegisterSpawn(ctx, childID)
	}
	return nil
}

func (r *RlmChildUsageAttributions) RecordChildUsage(ctx context.Context, report RlmChildUsageReport) bool {
	r.mu.Lock()
	forward := r.forward
	registered := r.children[report.RLMChildID]
	r.mu.Unlock()
	if forward != nil {
		return forward.RecordChildUsage(ctx, report)
	}
	if registered == "" {
		registered = r.adoptFromFallback(report.RLMChildID)
	}
	if registered == "" {
		return true
	}
	r.mu.Lock()
	forward = r.forward
	if forward != nil {
		r.mu.Unlock()
		return forward.RecordChildUsage(ctx, report)
	}
	for i, batch := range report.Batches {
		rowID := fmt.Sprintf("%s-%d", report.ReportID, i)
		origin := batch.Origin
		result, err := r.store.AppendAttribution(ctx, rowID, registered, batch.Usage, &origin)
		if err != nil {
			r.mu.Unlock()
			return false
		}
		r.bases[registered] = result.Usage
		if !result.Existing && r.telemetry != nil {
			r.telemetry.NoteChildUsageAttributed(batch.Usage)
		}
	}
	r.mu.Unlock()
	return true
}

func (r *RlmChildUsageAttributions) AdoptRegistrations(retired *RlmChildUsageAttributions) {
	retired.mu.Lock()
	retired.forward = r
	children := make(map[string]string, len(retired.children))
	for id, target := range retired.children {
		children[id] = target
	}
	bases := make(map[string]types.Usage, len(retired.bases))
	for id, usage := range retired.bases {
		bases[id] = usage
	}
	retired.mu.Unlock()
	r.mu.Lock()
	r.fallback = retired
	for id, target := range children {
		if _, ok := r.children[id]; !ok {
			r.children[id] = target
		}
	}
	for id, usage := range bases {
		if _, ok := r.bases[id]; !ok {
			r.bases[id] = usage
		}
	}
	r.mu.Unlock()
}

func (r *RlmChildUsageAttributions) ForgetChild(childID string) {
	r.mu.Lock()
	forward, fallback := r.forward, r.fallback
	delete(r.children, childID)
	r.mu.Unlock()
	if forward != nil {
		forward.ForgetChild(childID)
		return
	}
	for fallback != nil {
		fallback.mu.Lock()
		next := fallback.fallback
		delete(fallback.children, childID)
		fallback.mu.Unlock()
		fallback = next
	}
}

func (r *RlmChildUsageAttributions) adoptFromFallback(childID string) string {
	r.mu.Lock()
	fallback := r.fallback
	r.mu.Unlock()
	for fallback != nil {
		fallback.mu.Lock()
		target := fallback.children[childID]
		base, hasBase := fallback.bases[target]
		next := fallback.fallback
		fallback.mu.Unlock()
		if target != "" {
			r.mu.Lock()
			if _, ok := r.children[childID]; !ok {
				r.children[childID] = target
			}
			if hasBase {
				if _, ok := r.bases[target]; !ok {
					r.bases[target] = base
				}
			}
			r.mu.Unlock()
			return target
		}
		fallback = next
	}
	return ""
}
