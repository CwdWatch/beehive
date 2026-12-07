package core

import (
	"fmt"
	"strings"
	"testing"
)

func TestStaleProtocolReaderCannotDeliverReplacementReady(t *testing.T) {
	i := NewInner(KernelManagerOptions{})
	i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
	staleGeneration := i.currentGeneration()
	i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
	currentGeneration := i.currentGeneration()
	ready := make(chan ProtocolReadyResult, 1)
	i.guarded.lifecycle.startingMut().readyTx = ready

	frame := fmt.Sprintf("{\"event\":\"ready\",\"protocol\":%d}\n", REPLProtocolVersion)
	i.readProtocol(strings.NewReader(frame), staleGeneration)
	select {
	case result := <-ready:
		t.Fatalf("stale reader delivered replacement ready: %#v", result)
	default:
	}
	i.readProtocol(strings.NewReader(frame), currentGeneration)
	select {
	case result := <-ready:
		if result.err != nil || result.protocol != int64(REPLProtocolVersion) {
			t.Fatalf("current reader delivered unexpected ready: %#v", result)
		}
	default:
		t.Fatal("current reader did not deliver replacement ready")
	}
}
