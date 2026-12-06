package core

import (
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestLiveContextTokensUsesOnlyCurrentSuccessfulTurn(t *testing.T) {
	assistant := func(timestamp int64, stop agent.StopReason, usage agent.Usage) AgentMessage {
		return AgentMessage{Role: "assistant", Assistant: &agent.AssistantMessage{Timestamp: timestamp, StopReason: stop, Usage: usage}}
	}
	summary := AgentMessage{Role: "compactionSummary", Timestamp: 10}
	if _, ok := liveContextTokens([]AgentMessage{assistant(9, agent.StopReasonStop, agent.Usage{Input: 80, TotalTokens: 80}), summary}); ok {
		t.Fatal("usage before compaction must not trigger")
	}
	if _, ok := liveContextTokens([]AgentMessage{summary, assistant(11, agent.StopReasonError, agent.Usage{})}); ok {
		t.Fatal("failed unmeasured turn must not trigger")
	}
	got, ok := liveContextTokens([]AgentMessage{summary, assistant(11, agent.StopReasonStop, agent.Usage{Input: 80, TotalTokens: 80})})
	if !ok || got != 80 {
		t.Fatalf("fresh successful usage = (%d, %v), want (80, true)", got, ok)
	}
}

func (s *AgentSession) refineWithRefiner(options RefineOptions, source RefinementSource, model types.Model, refineCall RefinerFn) (RefinementResult, error) {
	stores, err := s.RefinementStores()
	if err != nil {
		return RefinementResult{}, err
	}
	committed, err := RunRefinement(s.Session, s.Agent, s.CompactionFlight, s.RefinementsInFlight, s.RefinementSignal(), s.AgentDir, options, source, model, RecordedRefinerCall(refineCall, "refine", s.Session, s.UsageStore), stores)
	return committed.Result, err
}

func TestDropFailedGoalContinuationUsesLastStandardMessage(t *testing.T) {
	goal := agent.AgentMessage{Role: "custom", Payload: map[string]any{"customType": "goal_context", "details": map[string]any{"kind": "continuation"}}}
	failed := agent.AgentMessage{Role: "assistant", Assistant: &agent.AssistantMessage{StopReason: agent.StopReasonError}}
	user := agent.AgentMessage{Role: "user", User: &agent.UserMessage{}}
	disclosure := agent.AgentMessage{Role: "custom", Payload: map[string]any{"customType": PROVIDER_RETRY_OUTCOME_CUSTOM_TYPE}}
	newSession := func(messages []agent.AgentMessage) (*AgentSession, *agent.Agent) {
		loop := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Messages: messages}})
		return &AgentSession{Agent: loop}, loop
	}

	preserved, loop := newSession([]agent.AgentMessage{goal, failed, user})
	preserved.DropFailedGoalContinuation()
	if got := loop.State().Messages; len(got) != 3 {
		t.Fatalf("trailing user must keep the failed turn and continuation: %d rows", len(got))
	}

	dropped, loop := newSession([]agent.AgentMessage{goal, failed, disclosure})
	dropped.DropFailedGoalContinuation()
	if got := loop.State().Messages; len(got) != 1 || got[0].Payload["customType"] != PROVIDER_RETRY_OUTCOME_CUSTOM_TYPE {
		t.Fatalf("trailing disclosure must not hide the failed pair: %#v", got)
	}
}
