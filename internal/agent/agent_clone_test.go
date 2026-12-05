package agent

import (
	"context"
	"testing"
)

func TestCloneWithOptionsCopiesLiveStateAndAppliesOverrides(t *testing.T) {
	initialPrompt := "initial prompt"
	initialModel := Model{ID: "initial-model"}
	initialThinking := ThinkingOff
	var stream StreamFn = func(context.Context, Model, LlmContext, StreamRequestOptions) (ModelStream, error) {
		return nil, nil
	}
	var beforeTool BeforeToolCallFn = func(context.Context, BeforeToolCallContext, AbortSignal) (*BeforeToolCallResult, error) {
		return nil, nil
	}
	parent := NewAgent(AgentOptions{
		InitialState:   AgentInitialState{SystemPrompt: &initialPrompt, Model: &initialModel, ThinkingLevel: &initialThinking},
		StreamFn:       stream,
		BeforeToolCall: beforeTool,
	})
	livePrompt := "live prompt"
	liveModel := Model{ID: "live-model"}
	parent.SetSystemPrompt(livePrompt)
	parent.SetModel(liveModel)
	parent.SetMessages([]AgentMessage{{}})
	parent.SetSteeringMode(QueueAll)
	parent.SetFollowUpMode(QueueAll)

	cloneID := "side-thread"
	transport := TransportSSE
	clone := parent.CloneWithOptions(AgentOptions{SessionID: &cloneID, Transport: &transport})
	state := clone.State()
	if state.SystemPrompt != livePrompt || state.Model.ID != liveModel.ID || len(state.Messages) != 1 {
		t.Fatalf("clone state = %+v", state)
	}
	if clone.options.StreamFn == nil || clone.options.BeforeToolCall == nil {
		t.Fatal("clone did not preserve parent callbacks")
	}
	if clone.SteeringMode() != QueueAll || clone.FollowUpMode() != QueueAll {
		t.Fatalf("clone queue modes = (%v, %v)", clone.SteeringMode(), clone.FollowUpMode())
	}
	if clone.options.SessionID == nil || *clone.options.SessionID != cloneID || clone.options.Transport == nil || *clone.options.Transport != transport {
		t.Fatalf("clone options = %+v", clone.options)
	}
	clone.SetMessages(nil)
	if got := len(parent.State().Messages); got != 1 {
		t.Fatalf("clone message mutation changed parent history: len=%d", got)
	}

	overridePrompt := "override prompt"
	overridden := parent.CloneWithOptions(AgentOptions{InitialState: AgentInitialState{SystemPrompt: &overridePrompt, Messages: []AgentMessage{}}})
	overriddenState := overridden.State()
	if overriddenState.SystemPrompt != overridePrompt || overriddenState.Model.ID != liveModel.ID || len(overriddenState.Messages) != 0 {
		t.Fatalf("overridden state = %+v", overriddenState)
	}
}
