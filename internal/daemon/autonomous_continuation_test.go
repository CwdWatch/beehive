package daemon

import (
	"context"
	"fmt"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
)

func TestAutonomousContinuationRetriesWorkThatSettlesBeforeHold(t *testing.T) {
	model := agent.Model{ID: "fixture", Provider: "fixture", API: "openai-completions"}
	provider := agent.NewScriptedProvider(model)
	provider.PushTextTurn("done")
	loop := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &model}, StreamFn: provider.Stream})
	engine := &AgentSessionEngine{autonomousContinuation: &AutonomousContinuationGate{}}
	engine.autonomousState = core.CreateAutonomousRuntimeState(nil, nil)
	core.SetAutonomousEnabled(&engine.autonomousState, true)
	engine.SetAutonomousDriver(core.NewShellAutonomousDriver(t.TempDir()))
	admitted := 0
	engine.SetWorkerCallbacks(EngineCallbacks{AutonomousAdmission: func(string, uint64) error { admitted++; return nil }})
	first := true
	engine.AdoptHandles(&BuiltHandles{TurnAgent: loop, BackgroundBashProbe: func() int {
		if first {
			first = false
			// Settlement runs before the outer probe returns its stale observation.
			if engine.RetryOwedAutonomousContinuation(context.Background()) {
				t.Error("settlement retried before the continuation was held")
			}
			return 1
		}
		return 0
	}})
	if err := loop.Prompt(context.Background(), agent.AgentPromptInput{Text: new("start")}); err != nil {
		t.Fatal(err)
	}
	if admitted != 1 || engine.autonomousContinuation.Held() {
		t.Fatalf("settlement race: admitted %d, held %v", admitted, engine.autonomousContinuation.Held())
	}
}

func TestAutonomousContinuationGateHoldsAndReleasesOnce(t *testing.T) {
	live := 1
	var admitted []string
	g := &AutonomousContinuationGate{}
	g.SetBackgroundBashProbe(func() int { return live })
	g.SetHooks(func(text string, _ uint64) error { admitted = append(admitted, text); return nil }, nil)
	if g.Hold("continue") || !g.Held() {
		t.Fatal("live work must hold continuation")
	}
	if g.WorkSettled() || len(admitted) != 0 {
		t.Fatal("live work must not release")
	}
	live = 0
	if !g.WorkSettled() || g.Held() {
		t.Fatal("settlement must consume held continuation")
	}
	if len(admitted) != 1 || admitted[0] != "continue" {
		t.Fatalf("unexpected admissions: %v", admitted)
	}
	if g.WorkSettled() || len(admitted) != 1 {
		t.Fatal("continuation must release only once")
	}
}

func TestAutonomousGateRetainsFailedAdmission(t *testing.T) {
	gate := &AutonomousContinuationGate{}
	calls := 0
	gate.SetHooks(func(string, uint64) error {
		calls++
		if calls == 1 {
			return fmt.Errorf("mailbox failed")
		}
		return nil
	}, nil)
	if gate.Hold("continue") || !gate.Held() {
		t.Fatal("failed admission was not retained")
	}
	if !gate.WorkSettled() || gate.Held() || calls != 2 {
		t.Fatalf("continuation was not retried: held=%t calls=%d", gate.Held(), calls)
	}
}

func TestAutonomousGateRetainsTakenWorkWhenPurgeFails(t *testing.T) {
	gate := &AutonomousContinuationGate{}
	live, admitted := 1, 0
	gate.SetBackgroundBashProbe(func() int { return live })
	gate.SetHooks(func(string, uint64) error { admitted++; return nil }, func() error { return fmt.Errorf("withdrawal failed") })
	gate.Hold("continue")
	_, _, _, epoch, ok := gate.takeOwed()
	if !ok {
		t.Fatal("expected held work")
	}
	if err := gate.Clear(); err == nil {
		t.Fatal("expected purge failure")
	}
	gate.finishOwed(epoch, false)
	live = 0
	if !gate.WorkSettled() || admitted != 1 || gate.Held() {
		t.Fatalf("held continuation was lost: admitted=%d held=%t", admitted, gate.Held())
	}
}

func TestAutonomousGateKeepsHeldWorkWhenPurgeFails(t *testing.T) {
	gate := &AutonomousContinuationGate{}
	gate.SetBackgroundBashProbe(func() int { return 1 })
	gate.SetHooks(nil, func() error { return fmt.Errorf("withdrawal failed") })
	gate.Hold("continue")
	if err := gate.Clear(); err == nil || !gate.Held() {
		t.Fatalf("failed purge lost held work: error=%v held=%t", err, gate.Held())
	}
}

func TestAutonomousContinuationGateClearPurgesAndDropsHeldText(t *testing.T) {
	live, purged, admitted := 1, 0, 0
	g := &AutonomousContinuationGate{}
	g.SetBackgroundBashProbe(func() int { return live })
	g.SetHooks(func(string, uint64) error { admitted++; return nil }, func() error { purged++; return nil })
	g.Hold("withdrawn")
	g.Clear()
	live = 0
	if g.WorkSettled() || g.Held() {
		t.Fatal("cleared continuation must not be released")
	}
	if admitted != 0 || purged != 1 {
		t.Fatalf("admitted=%d purged=%d", admitted, purged)
	}
}

func TestHeldAutonomousContinuationKeepsOriginatingAdmission(t *testing.T) {
	gate := &AutonomousContinuationGate{}
	oldCalls, newCalls, background := 0, 0, 1
	gate.SetBackgroundBashProbe(func() int { return background })
	gate.SetHooks(func(string, uint64) error { oldCalls++; return nil }, nil)
	if gate.Hold("old") {
		t.Fatal("continuation was not held")
	}
	gate.SetHooks(func(string, uint64) error { newCalls++; return nil }, nil)
	background = 0
	gate.WorkSettled()
	if oldCalls != 1 || newCalls != 0 {
		t.Fatalf("origin calls=%d replacement calls=%d", oldCalls, newCalls)
	}
}
