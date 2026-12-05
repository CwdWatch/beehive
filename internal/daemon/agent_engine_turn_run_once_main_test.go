package daemon

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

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
