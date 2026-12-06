package core

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestRefinementMessagesPreserveSourceAndRollback(t *testing.T) {
	scope := HarnessScopeGroup
	rollback := "refine_original"
	result := RefinementResult{ID: "refine_rollback", Summary: "Restore the shared entry", Scope: &scope, RollbackOf: &rollback}

	outcome := CreateRefinementOutcomeMessage(result)
	if outcome.CustomType != RefinementOutcomeCustomType || !outcome.Display || outcome.Content.Text != "Refinement complete: Restore the shared entry" {
		t.Fatalf("unexpected outcome row: %#v", outcome)
	}
	var outcomeDetails map[string]any
	if err := json.Unmarshal(outcome.Details, &outcomeDetails); err != nil {
		t.Fatal(err)
	}
	if outcomeDetails["rollbackOf"] != rollback || outcomeDetails["scope"] != string(scope) {
		t.Fatalf("outcome details = %#v", outcomeDetails)
	}

	notice := CreateRefinementNoticeMessage(result, RefinementAuto)
	if notice.CustomType != RefinementNoticeCustomType || notice.Display || notice.Content.Text == "" {
		t.Fatalf("unexpected notice row: %#v", notice)
	}
	var noticeDetails map[string]any
	if err := json.Unmarshal(notice.Details, &noticeDetails); err != nil {
		t.Fatal(err)
	}
	if noticeDetails["source"] != "auto" || noticeDetails["rollbackOf"] != rollback {
		t.Fatalf("notice details = %#v", noticeDetails)
	}
}

func TestSessionRefinementHistoryReadsOnlyAuditRows(t *testing.T) {
	result := RefinementResult{ID: "refine_audit", Summary: "Persist this"}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	fields := types.NewOrderedObject()
	fields.Set("customType", json.RawMessage(`"beehive.refinement"`))
	fields.Set("data", data)
	entries := []types.FileEntry{
		{Type: "custom", Fields: fields},
		{Type: "custom", Fields: func() types.OrderedObject {
			wrong := types.NewOrderedObject()
			wrong.Set("customType", json.RawMessage(`"other"`))
			wrong.Set("data", data)
			return wrong
		}()},
	}
	got := sessionRefinementHistory(entries)
	if len(got) != 1 || got[0].ID != result.ID {
		t.Fatalf("history = %#v", got)
	}
}

type refineUsageStore struct {
	modelUsage []ModelUsage
}

func (*refineUsageStore) LastAssistant(context.Context) (string, types.Usage, bool, error) {
	return "", types.Usage{}, false, nil
}

func (*refineUsageStore) AppendAttribution(context.Context, string, string, types.Usage, *types.ChildUsageOrigin) (ChildUsageAppendResult, error) {
	return ChildUsageAppendResult{}, nil
}

func (s *refineUsageStore) AppendModelUsage(_ context.Context, _ string, usage ModelUsage) error {
	s.modelUsage = append(s.modelUsage, usage)
	return nil
}

func (*refineUsageStore) ObserveBilledRows(context.Context, func(BilledRow)) error { return nil }

func TestRecordedRefinerCallPersistsUsageAndReturnsReply(t *testing.T) {
	store := &refineUsageStore{}
	session := &SessionManager{sessionID: "session-1"}
	want := types.AssistantMessage{Provider: "served-provider", Model: "served-model", Usage: types.Usage{Input: 7, Output: 5, CacheRead: 2, CacheWrite: 1, TotalTokens: 15, Cost: types.UsageCost{Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4, Total: 10}}}
	call := RecordedRefinerCall(func(types.Model, string, string) (types.AssistantMessage, error) {
		return want, nil
	}, "refine_review", session, store)

	got, err := call(types.Model{Provider: "openai", ID: "model-1"}, "system", "prompt")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reply = %#v, want %#v", got, want)
	}
	wantUsage := ModelUsage{
		Source: "refine_review", Provider: "served-provider", ModelID: "served-model",
		Usage: ModelTokenUsage{InputTokens: 7, OutputTokens: 5, CacheRead: 2, CacheWrite: 1, TotalTokens: 15, Cost: types.UsageCost{Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4, Total: 10}},
	}
	if len(store.modelUsage) != 1 || !reflect.DeepEqual(store.modelUsage[0], wantUsage) {
		t.Fatalf("recorded usage = %#v, want %#v", store.modelUsage, wantUsage)
	}
}
