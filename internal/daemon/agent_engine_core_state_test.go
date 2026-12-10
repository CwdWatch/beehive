package daemon

import (
	"testing"
	"time"
)

func TestCoreSessionHandleReadsDoNotWaitForStateLock(t *testing.T) {
	e := &AgentSessionEngine{}
	handles := &BuiltHandles{}
	e.AdoptHandles(handles)
	type state struct {
		live, built *BuiltHandles
		closed      bool
	}
	read := func() state { return state{e.LiveHandles(), e.BuiltHandles(), e.SessionIsClosed()} }
	done := make(chan state, 1)
	e.stateMu.Lock()
	go func() { done <- read() }()
	var got state
	var ready bool
	select {
	case got = <-done:
		ready = true
	case <-time.After(2 * time.Second):
	}
	e.stateMu.Unlock()
	if !ready {
		<-done
		t.Fatal("handle readers waited for stateMu")
	}
	if want := (state{handles, handles, false}); got != want {
		t.Fatalf("built state = %+v, want %+v", got, want)
	}
	e.stateMu.Lock()
	e.coreState.building = true
	e.publishCoreStateLocked()
	e.stateMu.Unlock()
	if got, want := read(), (state{nil, handles, false}); got != want {
		t.Fatalf("building state = %+v, want %+v", got, want)
	}
	e.stateMu.Lock()
	e.coreState.building = false
	e.publishCoreStateLocked()
	e.stateMu.Unlock()
	e.MarkSessionClosed()
	if got, want := read(), (state{nil, handles, true}); got != want {
		t.Fatalf("closed state = %+v, want %+v", got, want)
	}
	e.RetireHandles()
	if got, want := read(), (state{nil, nil, true}); got != want {
		t.Fatalf("retired state = %+v, want %+v", got, want)
	}
	e.ClearSessionClosed()
	if got, want := read(), (state{}); got != want {
		t.Fatalf("unbuilt state = %+v, want %+v", got, want)
	}
}
