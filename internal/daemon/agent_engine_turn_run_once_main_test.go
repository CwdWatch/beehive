package daemon

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestCanceledDaemonPromptAccountsPartialAutonomousUsage(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, APIKey: new("fixture"), TelemetryDisabled: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	model := types.Model{ID: "fixture", Provider: "fixture", Api: "openai-completions"}
	loopModel := agent.Model{ID: model.ID, Provider: model.Provider, API: model.Api}
	provider := agent.NewScriptedProvider(loopModel)
	steps := agent.TextTurnSteps(loopModel, "partial")
	for _, step := range steps {
		if step.Event.Partial != nil {
			step.Event.Partial.Usage = agent.Usage{Input: 2, Output: 3, CacheWrite: 7, CacheRead: 13}
		}
	}
	provider.PushTurn(agent.ScriptedTurn{Kind: agent.ScriptedStalled, Steps: steps[:len(steps)-1]})
	loop := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &loopModel}, StreamFn: provider.Stream})
	engine.SetCoreSessionFactory(func() (types.Model, error) { return model, nil }, func(context.Context, types.Model) (any, error) {
		return &core.SessionEngine{Session: &core.AgentSession{Agent: loop, Session: core.NewSessionManager(dir)}}, nil
	})
	engine.ConfigureAutonomousRuntime(&core.AgentAutonomousConfig{Enabled: new(true)}, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	forwardedAfterCancel := false
	err = engine.runPromptInner(ctx, FreshPrompt, PromptRequest{Message: "fixture", Source: "user"}, func(event EngineEvent) bool {
		if ctx.Err() != nil {
			forwardedAfterCancel = true
		}
		if event.Type == "assistant_update" {
			cancel()
		}
		return true
	}, &promptEpisode{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("prompt = %v, want cancellation", err)
	}
	if forwardedAfterCancel {
		t.Fatal("forwarded an event after caller cancellation")
	}
	if status := engine.AutonomousStatus(); status.TurnsUsed != 1 || status.TokensUsed != 12 {
		t.Fatalf("canceled usage = %d turns and %d tokens, want 1 turn and 12 tokens", status.TurnsUsed, status.TokensUsed)
	}
}

func TestRunOnceParkedListenerDoesNotForwardEvents(t *testing.T) {
	var parked atomic.Bool
	parked.Store(true)
	var emitted bool
	listener := &RunOnceEventListener{Parked: &parked, Emit: func(EngineEvent) bool {
		emitted = true
		return true
	}}
	if err := listener.Handle(agent.AgentEvent{Kind: "agentStart"}); err != nil {
		t.Fatal(err)
	}
	if emitted {
		t.Fatal("parked listener forwarded another seat's event")
	}
}

func TestRunOnceSeatsExcludeParkedDeliveriesFromDrainWait(t *testing.T) {
	state := &runOnceSeatState{changed: make(chan struct{})}
	leave := state.enter()
	state.setParked(true)
	if err := state.waitUntilOnlyParked(context.Background()); err != nil {
		t.Fatal(err)
	}
	state.setParked(false)
	leave()
	if err := state.waitUntilOnlyParked(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestRunTurnOnceRejectsMissingHandles(t *testing.T) {
	result, err := RunTurnOnce(context.Background(), RunOnceOptions{})
	if err == nil || result.Kind != TurnOnceAborted {
		t.Fatalf("RunTurnOnce() = (%#v, %v), want aborted result and validation error", result, err)
	}
}
