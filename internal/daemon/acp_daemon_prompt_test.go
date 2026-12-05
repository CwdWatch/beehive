package daemon

import (
	"github.com/csmoke66/beehive/internal/core"
	"testing"
)

type promptBackend struct{}

func (promptBackend) Prompt(string, string, string, []AcpImageBlock) (<-chan map[string]any, error) {
	events := make(chan map[string]any, 1)
	events <- map[string]any{"type": "message_end", "message": map[string]any{"stopReason": "length"}}
	close(events)
	return events, nil
}
func (promptBackend) CancelPrompt(string, string) error           { return nil }
func (promptBackend) WaitForIdle(string) error                    { return nil }
func (promptBackend) OutstandingSubagents(string) (uint64, error) { return 0, nil }
func (promptBackend) PromptAutonomousStatus(string, bool) (*core.AgentAutonomousStatus, uint64, error) {
	return &core.AgentAutonomousStatus{}, 0, nil
}

type cancelDuringSettlement struct{ state *AcpDaemonState }

func (b cancelDuringSettlement) Prompt(string, string, string, []AcpImageBlock) (<-chan map[string]any, error) {
	events := make(chan map[string]any, 1)
	events <- map[string]any{"type": "message_end", "message": map[string]any{"stopReason": "end_turn"}}
	close(events)
	return events, nil
}
func (b cancelDuringSettlement) CancelPrompt(string, string) error { return nil }
func (b cancelDuringSettlement) WaitForIdle(string) error {
	b.state.mu.Lock()
	b.state.Session.Turn.Cancelled = true
	b.state.mu.Unlock()
	return nil
}
func (cancelDuringSettlement) OutstandingSubagents(string) (uint64, error) { return 0, nil }
func (cancelDuringSettlement) PromptAutonomousStatus(string, bool) (*core.AgentAutonomousStatus, uint64, error) {
	return &core.AgentAutonomousStatus{}, 0, nil
}
func TestAcpPromptReflectsCancellationDuringTerminalSettlement(t *testing.T) {
	sink := make(AcpFrameSink, 8)
	producer := NewAcpUpdateProducer("s", sink)
	state := NewAcpDaemonState(AcpDaemonBinding{})
	state.AcpReserveSessionSlot()
	state.AcpAdmitHostedSession(&AcpHostedSession{AcpSessionID: "s", DaemonActiveSessionID: "active", Producer: producer})
	producer.CommitSessionNewResponse()
	reply := AcpRunPrompt(1, map[string]any{"sessionId": "s", "prompt": []any{map[string]any{"type": "text", "text": "hello"}}}, "turn", state, cancelDuringSettlement{state})
	if reply["result"].(map[string]any)["stopReason"] != "cancelled" {
		t.Fatalf("%v", reply)
	}
}

func TestAcpPromptPublishesCompletionAndQuiescenceBeforeReply(t *testing.T) {
	sink := make(AcpFrameSink, 8)
	p := NewAcpUpdateProducer("s", sink)
	s := NewAcpDaemonState(AcpDaemonBinding{})
	s.AcpReserveSessionSlot()
	s.AcpAdmitHostedSession(&AcpHostedSession{AcpSessionID: "s", DaemonActiveSessionID: "active", Producer: p})
	p.CommitSessionNewResponse()
	reply := AcpRunPrompt(1, map[string]any{"sessionId": "s", "prompt": []any{map[string]any{"type": "text", "text": "hello"}}}, "turn", s, promptBackend{})
	if reply["result"].(map[string]any)["stopReason"] != "max_tokens" {
		t.Fatalf("%v", reply)
	}
	if len(sink) != 3 {
		t.Fatalf("frames=%d", len(sink))
	}
	if sink[0]["method"] != "session/update" || sink[2]["method"] != "session/update" {
		t.Fatalf("%v", sink)
	}
	if s.AcpFinishPrompt("turn") {
		t.Fatal("turn should have been released")
	}
}
