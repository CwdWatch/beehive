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

func TestRefinementConversationProjectsCompactionAndReleaseMetadata(t *testing.T) {
	messages := []types.AgentMessage{
		{Role: "compactionSummary", Raw: json.RawMessage(`{"summary":"prior work","tokensBefore":123,"harnessDigest":"hidden digest"}`)},
		{Role: "assistant", Raw: json.RawMessage(`{"content":[{"type":"toolCall","id":"release-1","name":"python_repl","arguments":{"code":"rlm.release()"}}]}`)},
		{Role: "toolResult", Raw: json.RawMessage(`{"toolCallId":"release-1","toolName":"python_repl","content":[{"type":"text","text":"released"}],"isError":false,"details":{"releasedBytes":1234}}`)},
	}
	want := "[Compaction summary]: prior work\n\n[Assistant tool calls]: #1 python_repl(code=\"rlm.release()\")\n\n[Tool result (python_repl) #1]: released"
	if got := conversationText(messages, 80_000); got != want {
		t.Fatalf("conversation projection:\n got: %q\nwant: %q", got, want)
	}
}

func TestRefinementConversationHonorsReleasedExchanges(t *testing.T) {
	messages := []types.AgentMessage{
		{Role: "assistant", Raw: json.RawMessage(`{"role":"assistant","timestamp":10,"content":[{"type":"toolCall","id":"a","name":"bash","arguments":{}}]}`)},
		{Role: "toolResult", Raw: json.RawMessage(`{"role":"toolResult","timestamp":11,"toolCallId":"a","toolName":"bash","content":[{"type":"text","text":"secret output"}],"isError":false}`)},
		{Role: "assistant", Raw: json.RawMessage(`{"role":"assistant","timestamp":12,"content":[{"type":"toolCall","id":"b","name":"python_repl","arguments":{}}]}`)},
		{Role: "toolResult", Raw: json.RawMessage(`{"role":"toolResult","timestamp":13,"toolCallId":"b","toolName":"python_repl","content":[{"type":"text","text":"done"}],"isError":false,"details":{"releaseToolOutputs":{"exchanges":[["a",10,11]]}}}`)},
	}
	want := "[Assistant tool calls]: #1 python_repl()\n\n[Tool result (python_repl) #1]: done"
	if got := conversationText(messages, 80_000); got != want {
		t.Fatalf("released exchange projection: got %q, want %q", got, want)
	}
}

func TestRefinementConversationHonorsReleasedBody(t *testing.T) {
	messages := []types.AgentMessage{
		{Role: "toolResult", Raw: json.RawMessage(`{"role":"toolResult","timestamp":1,"toolCallId":"a","toolName":"bash","content":[{"type":"text","text":"secret output"}],"isError":false}`)},
		{Role: "toolResult", Raw: json.RawMessage(`{"role":"toolResult","timestamp":2,"toolCallId":"b","toolName":"python_repl","content":[{"type":"text","text":"done"}],"isError":false,"details":{"releaseToolOutputs":"last"}}`)},
	}
	want := "[Tool result (bash)]: [tool output released]\n\n[Tool result (python_repl)]: done"
	if got := conversationText(messages, 80_000); got != want {
		t.Fatalf("released body projection: got %q, want %q", got, want)
	}
}

func TestParseAutoRefineReviewFieldTypes(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  AutoRefineReview
	}{
		{"null fields", `{"shouldRefine":null,"rationale":null,"instructions":null}`, AutoRefineReview{Rationale: "No rationale provided."}},
		{"wrong field types", `{"shouldRefine":"true","rationale":42,"instructions":true}`, AutoRefineReview{Rationale: "No rationale provided."}},
		{"missing fields", `{}`, AutoRefineReview{Rationale: "No rationale provided."}},
		{"valid empty strings", `{"shouldRefine":true,"rationale":"","instructions":""}`, AutoRefineReview{ShouldRefine: true, Instructions: new(string)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseAutoRefineReview(tc.input)
			if err != nil || got.ShouldRefine != tc.want.ShouldRefine || got.Rationale != tc.want.Rationale || (got.Instructions == nil) != (tc.want.Instructions == nil) || (got.Instructions != nil && *got.Instructions != *tc.want.Instructions) {
				t.Fatalf("got %+v, err %v; want %+v", got, err, tc.want)
			}
		})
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
