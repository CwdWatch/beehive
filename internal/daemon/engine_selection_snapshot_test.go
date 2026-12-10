package daemon

import (
	"testing"
	"time"
)

func TestModelSelectionReadersDoNotWaitForWriter(t *testing.T) {
	model := "original"
	state := NewModelSelectionState(EngineModelSelection{Model: &model})
	state.CacheEffectiveThinking("high")
	state.mu.Lock()
	done := make(chan EngineModelSelection, 1)
	go func() { done <- state.Current() }()
	select {
	case got := <-done:
		if got.Model == nil || *got.Model != model {
			state.mu.Unlock()
			t.Fatalf("selection: %+v", got)
		}
	case <-time.After(5 * time.Second):
		state.mu.Unlock()
		t.Fatal("selection reader blocked on writer")
	}
	state.mu.Unlock()
	next := "next"
	state.Configure(EngineModelSelection{Model: &next})
	if got := state.Current(); got.Model == nil || *got.Model != next {
		t.Fatalf("updated selection: %+v", got)
	}
	if _, ok := state.EffectiveThinking(); ok {
		t.Fatal("model change left stale thinking")
	}
}
