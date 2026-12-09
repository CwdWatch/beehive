package core

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestStaleProtocolReaderCannotDispatchHostRequest(t *testing.T) {
	calls := make(chan struct{}, 1)
	var handlers HostRequestHandlers
	handlers.Register("fake", func(HostRequestPayload) (json.RawMessage, error) {
		calls <- struct{}{}
		return json.RawMessage(`{}`), nil
	})
	i := NewInner(KernelManagerOptions{HostHandlers: handlers})
	i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
	staleGeneration := i.currentGeneration()
	i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
	currentGeneration := i.currentGeneration()
	replies := make(chan json.RawMessage, 2)
	i.writeProtocolFrame = func(frame json.RawMessage) error { replies <- frame; return nil }
	frame := "{\"event\":\"host_request\",\"id\":\"request\",\"data\":{\"type\":\"fake\"}}\n"
	i.readProtocol(strings.NewReader(frame), staleGeneration)
	i.hostRequests.Wait()
	select {
	case <-calls:
		t.Fatal("stale request invoked current host handler")
	default:
	}
	select {
	case reply := <-replies:
		t.Fatalf("stale request sent to replacement kernel: %s", reply)
	default:
	}
	i.readProtocol(strings.NewReader(frame), currentGeneration)
	i.hostRequests.Wait()
	select {
	case <-calls:
	default:
		t.Fatal("current request was not dispatched")
	}
	select {
	case <-replies:
	default:
		t.Fatal("current request was not answered")
	}
}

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
