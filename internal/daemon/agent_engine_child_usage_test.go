package daemon

import (
	"context"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

type childUsageTestStore struct {
	usage types.Usage
	rows  int
}

func (s *childUsageTestStore) LastAssistant(context.Context) (string, types.Usage, bool, error) {
	return "parent", s.usage, true, nil
}
func (s *childUsageTestStore) AppendAttribution(_ context.Context, _, _ string, usage types.Usage, _ *types.ChildUsageOrigin) (core.ChildUsageAppendResult, error) {
	core.AttributeChildUsage(&s.usage, usage)
	s.rows++
	return core.ChildUsageAppendResult{Usage: s.usage}, nil
}
func (*childUsageTestStore) AppendModelUsage(context.Context, string, core.ModelUsage) error {
	return nil
}
func (*childUsageTestStore) ObserveBilledRows(context.Context, func(core.BilledRow)) error {
	return nil
}

func TestAdoptChildUsageRoutesAndTransfersRegistrations(t *testing.T) {
	store := &childUsageTestStore{usage: types.Usage{Input: 5, TotalTokens: 5}}
	first := core.NewRlmChildUsageAttributions(store)
	if err := first.RegisterSpawn(context.Background(), "child"); err != nil {
		t.Fatal(err)
	}
	e := &AgentSessionEngine{children: NewSupervisorChildSessions(nil, "", "", "")}
	e.adoptChildUsage(&core.SessionEngine{RlmUsage: first})
	next := core.NewRlmChildUsageAttributions(store)
	if _, err := e.Session(context.Background(), func(context.Context) (any, error) {
		return &core.SessionEngine{RlmUsage: next}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if sink, ok := e.children.UsageSink().(ProducerUsageSink); !ok || sink.Producer != next {
		t.Fatal("child usage sink still points at the old session")
	}
	report := RLMChildUsageReport{ReportID: "r", ChildID: "child", Batches: []ChildUsageBatch{{Origin: ChildUsageSpawnTask, Usage: types.Usage{Input: 3, Output: 1, TotalTokens: 4}}}}
	if !e.children.UsageSink().Record(report) {
		t.Fatal("report rejected")
	}
	if store.rows != 1 || store.usage.Input != 8 || store.usage.TotalTokens != 5 {
		t.Fatalf("rows=%d usage=%+v", store.rows, store.usage)
	}
}

func TestChildUsageAggregatePreservesParentContext(t *testing.T) {
	got := addChildUsage(Usage{Input: 5, Output: 2, TotalTokens: 7}, Usage{Input: 3, TotalTokens: 3})
	if got.Input != 8 || got.TotalTokens != 7 {
		t.Fatalf("aggregate = %+v", got)
	}
}
