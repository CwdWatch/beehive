package core

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestPlanRefinementRollbackAndModelCall(t *testing.T) {
	global := HarnessScopeGlobal
	history := []RefinementResult{{
		ID: "prior", Summary: "create memory", Scope: &global,
		AppliedEdits: []AppliedRefinementEdit{{Action: RefinementActionCreate, Kind: RefinementKindMemory, ID: "memory-a", After: &HarnessEntry{Scope: &global}, Applied: true}},
	}}
	rollbackID := "prior"
	called := false
	rollbackState := EmptyHarnessState()
	plan, err := PlanRefinement(nil, &rollbackState, history, types.Model{}, RefineOptions{RollbackID: &rollbackID}, func(types.Model, string, string) (types.AssistantMessage, error) {
		called = true
		return types.AssistantMessage{}, nil
	})
	if err != nil || called || plan.RollbackOf == nil || *plan.RollbackOf != rollbackID || plan.RollbackScope == nil || *plan.RollbackScope != global {
		t.Fatalf("rollback plan mismatch: plan=%+v err=%v called=%v", plan, err, called)
	}
	if len(plan.Proposal.Edits) != 1 || plan.Proposal.Edits[0].Action != RefinementActionDelete || plan.Proposal.Edits[0].ID != "memory-a" {
		t.Fatalf("rollback edits mismatch: %+v", plan.Proposal.Edits)
	}

	instructions := "keep the change local"
	model := types.Model{ContextWindow: 100_000, MaxTokens: 4_000}
	state := EmptyHarnessState()
	messages := []types.AgentMessage{{Role: "user", Raw: json.RawMessage(`{"content":"hello"}`)}}
	called = false
	plan, err = PlanRefinement(messages, &state, nil, model, RefineOptions{Instructions: &instructions}, func(requestModel types.Model, systemPrompt, userPrompt string) (types.AssistantMessage, error) {
		called = true
		if requestModel.MaxTokens == 0 || !strings.Contains(systemPrompt, "continual harness") || !strings.Contains(userPrompt, "hello") || !strings.Contains(userPrompt, instructions) {
			t.Fatalf("unexpected refinement request: max=%d system=%q prompt=%q", requestModel.MaxTokens, systemPrompt, userPrompt)
		}
		return types.AssistantMessage{
			StopReason: types.StopReasonStop,
			Content:    []types.AssistantContentBlock{{Type: "text", Text: &types.TextContent{Text: `{"summary":"ok","rationale":"evidence","expectedOutcome":"reuse","edits":[]}`}}},
		}, nil
	})
	if err != nil || !called || plan.Proposal.Summary != "ok" || !strings.HasPrefix(plan.ID, "refine_") || len(plan.ID) != len("refine_")+17 {
		t.Fatalf("model refinement plan mismatch: plan=%+v err=%v called=%v", plan, err, called)
	}
}

func TestReviewAutoRefineParsesGateResponse(t *testing.T) {
	model := types.Model{ContextWindow: 20_000, MaxTokens: 3_000}
	state := EmptyHarnessState()
	review, err := ReviewAutoRefine(nil, &state, nil, model, AutoRefineReviewContext{Reason: "checkpoint", TurnsSinceLastReview: 7}, func(types.Model, string, string) (types.AssistantMessage, error) {
		return types.AssistantMessage{
			StopReason: types.StopReasonStop,
			Content:    []types.AssistantContentBlock{{Type: "text", Text: &types.TextContent{Text: `{"shouldRefine":true,"rationale":"repeated issue","instructions":"record a local note"}`}}},
		}, nil
	})
	if err != nil || !review.ShouldRefine || review.Rationale != "repeated issue" || review.Instructions == nil || *review.Instructions != "record a local note" {
		t.Fatalf("auto-refine review mismatch: review=%+v err=%v", review, err)
	}
}
