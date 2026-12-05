package daemon

import "testing"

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
