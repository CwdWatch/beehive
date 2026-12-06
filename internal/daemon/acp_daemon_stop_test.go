package daemon

import (
	"fmt"
	"reflect"
	"sync"
	"testing"
)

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
