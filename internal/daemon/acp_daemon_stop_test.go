package daemon

import (
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestAcpCancelWithoutStringSessionIDDoesNotWaitForClose(t *testing.T) {
	state := NewAcpDaemonState(AcpDaemonBinding{})
	state.AcpReserveSessionSlot()
	state.AcpAdmitHostedSession(&AcpHostedSession{AcpSessionID: "s"})
	AcpFrameOrderPrefix("session/close", 1, map[string]any{"sessionId": "s"}, state, "")
	for _, params := range []map[string]any{{}, {"sessionId": nil}, {"sessionId": 42}} {
		got := AcpFrameOrderPrefix("session/cancel", nil, params, state, "")
		if cancel := got.Params.(AcpCancelState); cancel.Order != AcpCancelNone {
			t.Fatalf("params %v: got cancel order %+v", params, cancel)
		}
	}
}

func TestAcpFrameOrderPrefixAdmitsAndRefusesPrompt(t *testing.T) {
	state := NewAcpDaemonState(AcpDaemonBinding{})
	state.AcpReserveSessionSlot()
	state.AcpAdmitHostedSession(&AcpHostedSession{AcpSessionID: "s"})
	a := AcpFrameOrderPrefix("session/prompt", 1, map[string]any{"sessionId": "s"}, state, "turn")
	if a.Order != AcpFrameAdmitPrompt {
		t.Fatalf("%+v", a)
	}
	b := AcpFrameOrderPrefix("session/prompt", 2, map[string]any{"sessionId": "s"}, state, "next")
	if b.Order != AcpFrameRefused {
		t.Fatalf("%+v", b)
	}
}

type stopBackend struct {
	calls         []string
	cancelFailure bool
}

func (b *stopBackend) AcquireInputPause(_, key string) (string, error) {
	b.calls = append(b.calls, "pause:"+key)
	return "pause-1", nil
}
func (b *stopBackend) AbortAndClearQueue(string) error {
	b.calls = append(b.calls, "abort")
	return nil
}
func (b *stopBackend) CancelOwnedAdmission(_, id string) error {
	b.calls = append(b.calls, "admission:"+id)
	return nil
}
func (b *stopBackend) WaitForIdle(string) error { b.calls = append(b.calls, "idle"); return nil }
func (b *stopBackend) RlmChildren(string) ([]map[string]any, error) {
	b.calls = append(b.calls, "children")
	return []map[string]any{{"id": "a"}, {"id": "b"}}, nil
}
func (b *stopBackend) CancelRlmChild(_, id string) error {
	b.calls = append(b.calls, "child:"+id)
	if b.cancelFailure && id == "a" {
		return fmt.Errorf("cancel failed")
	}
	return nil
}
func (b *stopBackend) ReleaseInputPause(_, id string) error {
	b.calls = append(b.calls, "release:"+id)
	return nil
}
func TestAcpCancelStopOrdersWorkAndKeepsLeaseOnFailure(t *testing.T) {
	s := NewAcpDaemonState(AcpDaemonBinding{})
	s.AcpReserveSessionSlot()
	s.AcpAdmitHostedSession(&AcpHostedSession{AcpSessionID: "s", DaemonActiveSessionID: "active"})
	if !s.AcpAdmitPrompt("s", "turn") {
		t.Fatal("prompt")
	}
	order := AcpArmCancel(s, "s")
	if order.Order != AcpCancelArmed || order.AdmissionID != "turn" {
		t.Fatalf("%+v", order)
	}
	backend := &stopBackend{cancelFailure: true}
	if AcpRunCancelStop(s, backend, "s", "turn") == nil {
		t.Fatal("missing child failure")
	}
	want := []string{"pause:s/stop", "abort", "admission:turn", "idle", "children", "child:a", "child:b"}
	if !reflect.DeepEqual(backend.calls, want) {
		t.Fatalf("%v", backend.calls)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Session.StopFailure == "" || s.Session.InputPauseID != "pause-1" {
		t.Fatalf("%+v", s.Session)
	}
}
func TestAcpCloseRefusesDuplicateCloseWithoutReplacingCompletion(t *testing.T) {
	s := NewAcpDaemonState(AcpDaemonBinding{})
	s.AcpReserveSessionSlot()
	s.AcpAdmitHostedSession(&AcpHostedSession{AcpSessionID: "s"})
	first := AcpFrameOrderPrefix("session/close", 1, map[string]any{"sessionId": "s"}, s, "")
	if first.Order != AcpFrameClose {
		t.Fatalf("first close: %+v", first)
	}
	done := s.CloseDone
	second := AcpFrameOrderPrefix("session/close", 2, map[string]any{"sessionId": "s"}, s, "")
	if second.Order != AcpFrameRefused || second.Message != "ACP session is already closing: s" {
		t.Fatalf("duplicate close: %+v", second)
	}
	if s.CloseDone != done {
		t.Fatal("duplicate close replaced the completion channel")
	}
}

type attachedCloseFixture struct {
	AcpIncomingBackend
	paused bool
}

func (b *attachedCloseFixture) AcquireInputPause(string, string) (string, error) {
	b.paused = true
	return "held", nil
}
func (*attachedCloseFixture) AbortAndClearQueue(string) error              { return nil }
func (*attachedCloseFixture) WaitForIdle(string) error                     { return nil }
func (*attachedCloseFixture) RlmChildren(string) ([]map[string]any, error) { return nil, nil }
func (*attachedCloseFixture) ClearAcpMcpServers(string, string) error      { return nil }

func TestAttachedAcpCompletesReservedClose(t *testing.T) {
	state := NewAcpDaemonState(AcpDaemonBinding{})
	state.AcpReserveSessionSlot()
	state.AcpAdmitHostedSession(&AcpHostedSession{AcpSessionID: "saved", DaemonActiveSessionID: "active"})
	backend := &attachedCloseFixture{}
	sink := make(AcpFrameSink, 1)
	var handlers, prompts sync.WaitGroup
	events := &attachedAcpEventLoop{}
	line := `{"jsonrpc":"2.0","id":1,"method":"session/close","params":{"sessionId":"saved"}}`
	if err := handleAttachedAcpInput(line, state, backend, "fixture", sink, &handlers, &prompts, events); err != nil {
		t.Fatal(err)
	}
	handlers.Wait()
	select {
	case reply := <-sink:
		if _, ok := reply["result"]; !ok {
			t.Fatalf("close failed: %+v", reply)
		}
	default:
		t.Fatal("missing close reply")
	}
	if !backend.paused || state.Session != nil || state.ClosedInputPauseID != "held" || !state.AcpReserveSessionSlot() {
		t.Fatal("close did not retain its pause and release the hosted slot")
	}
}

type inheritedPauseFixture struct {
	AcpSessionAdmissionBackend
	released chan string
	resume   chan struct{}
}

func (*inheritedPauseFixture) ConnectionState(string) (map[string]any, error)      { return nil, nil }
func (*inheritedPauseFixture) AvailableModels(string) ([]PickerModelChoice, error) { return nil, nil }
func (*inheritedPauseFixture) RlmChildren(string) ([]map[string]any, error)        { return nil, nil }
func (b *inheritedPauseFixture) ReleaseInputPause(_, id string) error {
	b.released <- id
	<-b.resume
	return nil
}

func TestAcpReloadInheritsPauseBeforeReplyAndDoesNotClearNewClose(t *testing.T) {
	binding := AcpDaemonBinding{SessionID: "saved", ActiveSessionID: "active"}
	state := NewAcpDaemonState(binding)
	state.ClosedInputPauseID, state.ClosedInputPauseKey = "old-pause", "old-key"
	backend := &inheritedPauseFixture{released: make(chan string, 1), resume: make(chan struct{})}
	sink := make(AcpFrameSink, 1)
	admitted := make(chan bool, 1)
	go func() { admitted <- AcpAdmitSession(1, nil, binding, nil, true, state, backend, sink) }()
	defer close(backend.resume)
	select {
	case id := <-backend.released:
		if id != "old-pause" {
			t.Fatalf("released %q", id)
		}
	case <-time.After(time.Second):
		t.Fatal("admission did not release the previous pause")
	}
	select {
	case reply := <-sink:
		if _, ok := reply["result"]; !ok {
			t.Fatalf("admission failed: %+v", reply)
		}
	default:
		t.Fatal("admission did not acknowledge before release")
	}
	state.mu.Lock()
	id, key := state.Session.InputPauseID, state.Session.InputPauseKey
	// Simulate another close completing while the old release is in flight.
	state.Session = nil
	state.ClosedInputPauseID, state.ClosedInputPauseKey = "new-pause", "new-key"
	state.mu.Unlock()
	if id != "old-pause" || key != "old-key" {
		t.Errorf("reloaded session inherited (%q, %q), want the old pause", id, key)
	}
	backend.resume <- struct{}{}
	if !<-admitted {
		t.Fatal("admission failed")
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.ClosedInputPauseID != "new-pause" || state.ClosedInputPauseKey != "new-key" {
		t.Fatalf("old release cleared newer pause: %q %q", state.ClosedInputPauseID, state.ClosedInputPauseKey)
	}
}

type acpRebindFixture struct {
	inheritedPauseFixture
	completed, detached []string
}

func (b *acpRebindFixture) CompleteOwnedSession(id string) error {
	b.completed = append(b.completed, id)
	return nil
}
func (b *acpRebindFixture) DetachSession(id string) error {
	b.detached = append(b.detached, id)
	return nil
}

func TestAcpRebindRespectsPreviousWorkerOwnership(t *testing.T) {
	for _, tc := range []struct {
		name                string
		owned               bool
		completed, detached []string
	}{
		{name: "owned", owned: true, completed: []string{"old"}},
		{name: "resident", detached: []string{"old"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := NewAcpDaemonState(AcpDaemonBinding{ActiveSessionID: "old", ClientOwned: tc.owned})
			backend := &acpRebindFixture{}
			binding := AcpDaemonBinding{ActiveSessionID: "new", SessionID: "saved"}
			sink := make(AcpFrameSink, 1)
			if !AcpAdmitSession(1, nil, binding, nil, true, state, backend, sink) {
				t.Fatal("admission failed")
			}
			defer state.Session.Producer.Close()
			if !reflect.DeepEqual(backend.completed, tc.completed) || !reflect.DeepEqual(backend.detached, tc.detached) {
				t.Fatalf("completed = %v; detached = %v", backend.completed, backend.detached)
			}
			if state.Binding != binding {
				t.Fatalf("binding = %+v", state.Binding)
			}
		})
	}
}

func TestAcpCancelWaitsForAdmittedClose(t *testing.T) {
	s := NewAcpDaemonState(AcpDaemonBinding{})
	s.AcpReserveSessionSlot()
	s.AcpAdmitHostedSession(&AcpHostedSession{AcpSessionID: "s"})
	s.AcpCloseHostedSession("s")
	order := AcpArmCancel(s, "s")
	if order.Order != AcpCancelWaitForClose || order.Done == nil {
		t.Fatalf("%+v", order)
	}
}
