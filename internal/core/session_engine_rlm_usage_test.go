package core

import (
	"context"
	"sync"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

type rlmUsageTestStore struct {
	mu        sync.Mutex
	aggregate types.Usage
	rows      map[string]types.Usage
}

func (s *rlmUsageTestStore) LastAssistant(context.Context) (string, types.Usage, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return "parent", s.aggregate, true, nil
}

func (s *rlmUsageTestStore) AppendAttribution(_ context.Context, rowID, _ string, child types.Usage, _ *types.ChildUsageOrigin) (ChildUsageAppendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if aggregate, ok := s.rows[rowID]; ok {
		return ChildUsageAppendResult{Usage: aggregate, Existing: true}, nil
	}
	AttributeChildUsage(&s.aggregate, child)
	s.rows[rowID] = s.aggregate
	return ChildUsageAppendResult{Usage: s.aggregate}, nil
}

func (*rlmUsageTestStore) AppendModelUsage(context.Context, string, ModelUsage) error { return nil }
func (*rlmUsageTestStore) ObserveBilledRows(context.Context, func(BilledRow)) error   { return nil }

func TestRlmChildUsageAttributionsDeduplicatesReports(t *testing.T) {
	store := &rlmUsageTestStore{aggregate: types.Usage{Input: 4, TotalTokens: 4}, rows: map[string]types.Usage{}}
	producer := NewRlmChildUsageAttributions(store)
	counters := &SessionCounters{}
	telemetry := &SessionTelemetry{counters: counters}
	producer.SetTelemetry(telemetry)
	if err := producer.RegisterSpawn(context.Background(), "child"); err != nil {
		t.Fatal(err)
	}
	report := RlmChildUsageReport{ReportID: "observation", RLMChildID: "child", Batches: []RlmChildUsageBatch{{Origin: types.ChildUsageOrigin("spawn_task"), Usage: types.Usage{Input: 3, Output: 1, TotalTokens: 4}}}}
	if !producer.RecordChildUsage(context.Background(), report) {
		t.Fatal("first report was not persisted")
	}
	if !producer.RecordChildUsage(context.Background(), report) {
		t.Fatal("retry was not accepted")
	}
	if len(store.rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(store.rows))
	}
	if store.aggregate.Input != 7 || store.aggregate.Output != 1 || store.aggregate.TotalTokens != 4 {
		t.Fatalf("aggregate = %+v", store.aggregate)
	}
	if counters.values.rlmChildUsageCount != 1 {
		t.Fatalf("attributed count = %d, want 1", counters.values.rlmChildUsageCount)
	}
}

func TestRlmChildUsageAttributionsHandoffAndForget(t *testing.T) {
	store := &rlmUsageTestStore{aggregate: types.Usage{Input: 2, TotalTokens: 2}, rows: map[string]types.Usage{}}
	retired := NewRlmChildUsageAttributions(store)
	if err := retired.RegisterSpawn(context.Background(), "child"); err != nil {
		t.Fatal(err)
	}
	next := NewRlmChildUsageAttributions(store)
	next.AdoptRegistrations(retired)
	report := RlmChildUsageReport{ReportID: "late", RLMChildID: "child", Batches: []RlmChildUsageBatch{{Origin: types.ChildUsageOrigin("agent_message"), Usage: types.Usage{Output: 2, TotalTokens: 2}}}}
	if !retired.RecordChildUsage(context.Background(), report) {
		t.Fatal("late report was not forwarded")
	}
	if len(store.rows) != 1 {
		t.Fatalf("rows after handoff = %d, want 1", len(store.rows))
	}
	next.ForgetChild("child")
	if !next.RecordChildUsage(context.Background(), report) {
		t.Fatal("forgotten report should be treated as no longer owed")
	}
	if len(store.rows) != 1 {
		t.Fatalf("rows after forget = %d, want 1", len(store.rows))
	}
}
