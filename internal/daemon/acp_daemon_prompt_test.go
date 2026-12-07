package daemon

import (
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestAcpFinishPromptOnlySealsItsProducerTurn(t *testing.T) {
	producer := NewAcpUpdateProducer("s", nil)
	state := NewAcpDaemonState(AcpDaemonBinding{})
	state.Session = &AcpHostedSession{AcpSessionID: "s", Producer: producer}
	if !state.AcpAdmitPrompt("s", "old") {
		t.Fatal("old prompt was not admitted")
	}
	// Model the producer advancing before the older cleanup reaches it.
	newTurn := producer.BeginPrompt()
	if !state.AcpFinishPrompt("old") || producer.ActivePromptTurn() != newTurn {
		t.Fatalf("older cleanup cleared producer turn %d", newTurn)
	}
}

func drainAcpFrames(sink AcpFrameSink) []map[string]any {
	frames := make([]map[string]any, 0, len(sink))
	for len(sink) != 0 {
		frames = append(frames, <-sink)
	}
	return frames
}

type promptBackend struct{}

func (promptBackend) Prompt(string, string, string, []AcpImageBlock) (<-chan map[string]any, AcpPromptResponse, error) {
	events := make(chan map[string]any, 1)
	events <- map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "stopReason": "length"}}
	close(events)
	return events, AcpPromptResponse{Success: true}, nil
}
func (promptBackend) PromptRlmChildren(string) ([]any, error) { return nil, nil }
func (promptBackend) PromptAutonomousStatus(string, bool) (*core.AgentAutonomousStatus, uint64, error) {
	return &core.AgentAutonomousStatus{}, 0, nil
}

type armCancelBackend struct {
	promptBackend
	state *AcpDaemonState
	armed chan struct{}
}

func (b armCancelBackend) Prompt(sessionID, admissionID, text string, images []AcpImageBlock) (<-chan map[string]any, AcpPromptResponse, error) {
	AcpArmCancel(b.state, "s")
	close(b.armed)
	return b.promptBackend.Prompt(sessionID, admissionID, text, images)
}

func TestAcpCancelledPromptWaitsForStopBeforeReply(t *testing.T) {
	state := NewAcpDaemonState(AcpDaemonBinding{})
	state.AcpReserveSessionSlot()
	state.AcpAdmitHostedSession(&AcpHostedSession{AcpSessionID: "s", Producer: NewAcpUpdateProducer("s", nil)})
	armed := make(chan struct{})
	reply := make(chan map[string]any, 1)
	go func() {
		reply <- AcpRunPrompt(1, map[string]any{"sessionId": "s", "prompt": []any{map[string]any{"type": "text", "text": "hello"}}}, "turn", state, armCancelBackend{state: state, armed: armed})
	}()
	<-armed
	// Wait until the prompt producer has sealed, without completing the stop.
	for state.Session.Producer.ActivePromptTurn() != 0 {
		runtime.Gosched()
	}
	select {
	case got := <-reply:
		t.Fatalf("prompt replied before stop completed: %v", got)
	case <-time.After(50 * time.Millisecond):
	}
	finishAcpStop(state, "s", "", "", nil)
	got := <-reply
	if got["result"].(map[string]any)["stopReason"] != "cancelled" {
		t.Fatalf("reply=%v", got)
	}
}

type cancelDuringSettlement struct{ state *AcpDaemonState }

func (b cancelDuringSettlement) Prompt(string, string, string, []AcpImageBlock) (<-chan map[string]any, AcpPromptResponse, error) {
	events := make(chan map[string]any, 1)
	events <- map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "stopReason": "end_turn"}}
	close(events)
	return events, AcpPromptResponse{Success: true}, nil
}
func (cancelDuringSettlement) PromptRlmChildren(string) ([]any, error) { return nil, nil }
func (b cancelDuringSettlement) PromptAutonomousStatus(_ string, wait bool) (*core.AgentAutonomousStatus, uint64, error) {
	if wait {
		b.state.mu.Lock()
		b.state.Session.Turn.Cancelled = true
		b.state.mu.Unlock()
	}
	return &core.AgentAutonomousStatus{}, 0, nil
}
func TestAcpOutstandingSubagentsCountsOnlyQueuedAndRunning(t *testing.T) {
	children := []any{
		map[string]any{"status": "queued"},
		map[string]any{"status": "running"},
		map[string]any{"status": "completed"},
		map[string]any{"status": "failed"},
		"malformed",
	}
	if got := AcpOutstandingSubagents(children); got != 2 {
		t.Fatalf("outstanding=%d", got)
	}
}

func TestAcpPromptBlockFailureSealsProducerTurn(t *testing.T) {
	sink := make(AcpFrameSink, 8)
	producer := NewAcpUpdateProducer("s", sink)
	state := NewAcpDaemonState(AcpDaemonBinding{})
	state.AcpReserveSessionSlot()
	state.AcpAdmitHostedSession(&AcpHostedSession{AcpSessionID: "s", DaemonActiveSessionID: "active", Producer: producer})
	producer.CommitSessionNewResponse()
	reply := AcpRunPrompt(1, map[string]any{"sessionId": "s", "prompt": []any{map[string]any{"type": "image"}}}, "turn", state, promptBackend{})
	if reply["error"] == nil || producer.ActivePromptTurn() != 0 || state.AcpFinishPrompt("turn") {
		t.Fatalf("reply=%v active=%d", reply, producer.ActivePromptTurn())
	}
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
	if string(reply["result"].(map[string]any)["stopReason"].(AcpStopReason)) != "max_tokens" {
		t.Fatalf("%v", reply)
	}
	frames := drainAcpFrames(sink)
	if len(frames) != 3 {
		t.Fatalf("frames=%d", len(frames))
	}
	if frames[0]["method"] != "session/update" || frames[2]["method"] != "session/update" {
		t.Fatalf("%v", frames)
	}
	if s.AcpFinishPrompt("turn") {
		t.Fatal("turn should have been released")
	}
}

type promptStopEventsBackend struct{ promptBackend }

func (promptStopEventsBackend) Prompt(string, string, string, []AcpImageBlock) (<-chan map[string]any, AcpPromptResponse, error) {
	events := make(chan map[string]any, 3)
	events <- map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "stopReason": "length"}}
	events <- map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant"}}
	events <- map[string]any{"type": "message_end", "message": map[string]any{"role": "user", "stopReason": "length"}}
	close(events)
	return events, AcpPromptResponse{Success: true}, nil
}

func TestAcpPromptUsesLatestAssistantStopReason(t *testing.T) {
	producer := NewAcpUpdateProducer("s", make(AcpFrameSink, 8))
	state := NewAcpDaemonState(AcpDaemonBinding{})
	state.Session = &AcpHostedSession{AcpSessionID: "s", Producer: producer}
	producer.CommitSessionNewResponse()
	reply := AcpRunPrompt(1, map[string]any{"sessionId": "s", "prompt": []any{map[string]any{"type": "text", "text": "hello"}}}, "turn", state, promptStopEventsBackend{})
	if got := reply["result"].(map[string]any)["stopReason"]; got != AcpStopEndTurn {
		t.Fatalf("stopReason = %v, want end_turn", got)
	}
}

func TestAcpAdmittedPromptAfterSessionCloseIsCancelled(t *testing.T) {
	state := NewAcpDaemonState(AcpDaemonBinding{})
	reply := acpRunPromptAdmitted(1, map[string]any{"sessionId": "s", "prompt": []any{map[string]any{"type": "text", "text": "hello"}}}, "turn", state, promptBackend{})
	if got := reply["result"]; got == nil || got.(map[string]any)["stopReason"] != "cancelled" {
		t.Fatalf("reply = %v, want cancelled", reply)
	}
}

type failedSettlementBackend struct{ promptBackend }

func (failedSettlementBackend) PromptAutonomousStatus(_ string, wait bool) (*core.AgentAutonomousStatus, uint64, error) {
	if wait {
		return nil, 0, errors.New("barrier failed")
	}
	return &core.AgentAutonomousStatus{}, 0, nil
}

func TestAcpPromptFailureSealsTurnAndPublishesErrorBoundary(t *testing.T) {
	sink := make(AcpFrameSink, 8)
	producer := NewAcpUpdateProducer("s", sink)
	state := NewAcpDaemonState(AcpDaemonBinding{})
	state.AcpReserveSessionSlot()
	state.AcpAdmitHostedSession(&AcpHostedSession{AcpSessionID: "s", DaemonActiveSessionID: "active", Producer: producer})
	producer.CommitSessionNewResponse()
	reply := AcpRunPrompt(1, map[string]any{"sessionId": "s", "prompt": []any{map[string]any{"type": "text", "text": "hello"}}}, "turn", state, failedSettlementBackend{})
	if reply["error"] == nil || producer.ActivePromptTurn() != 0 || state.AcpFinishPrompt("turn") {
		t.Fatalf("reply=%v active=%d", reply, producer.ActivePromptTurn())
	}
	frames := drainAcpFrames(sink)
	if len(frames) == 0 {
		t.Fatal("no prompt frames")
	}
	last := frames[len(frames)-1]["params"].(map[string]any)["update"].(map[string]any)
	meta := last["_meta"].(map[string]any)[BeehiveMetaNamespace].(map[string]any)
	if meta["terminalQuiescenceExpected"] != false || meta["outcome"] != string(BeehiveError) {
		t.Fatalf("meta=%#v", meta)
	}
}

type failedPromptResponseBackend struct{ promptBackend }

func (failedPromptResponseBackend) Prompt(sessionID, admissionID, text string, images []AcpImageBlock) (<-chan map[string]any, AcpPromptResponse, error) {
	events, _, err := promptBackend{}.Prompt(sessionID, admissionID, text, images)
	return events, AcpPromptResponse{Error: "worker failed"}, err
}

func TestAcpPromptWorkerFailurePublishesErrorBoundary(t *testing.T) {
	sink := make(AcpFrameSink, 8)
	producer := NewAcpUpdateProducer("s", sink)
	state := NewAcpDaemonState(AcpDaemonBinding{})
	state.AcpReserveSessionSlot()
	state.AcpAdmitHostedSession(&AcpHostedSession{AcpSessionID: "s", DaemonActiveSessionID: "active", Producer: producer})
	producer.CommitSessionNewResponse()
	reply := AcpRunPrompt(1, map[string]any{"sessionId": "s", "prompt": []any{map[string]any{"type": "text", "text": "hello"}}}, "turn", state, failedPromptResponseBackend{})
	if reply["error"] == nil {
		t.Fatalf("reply=%v", reply)
	}
	frames := drainAcpFrames(sink)
	if len(frames) == 0 {
		t.Fatal("no prompt frames")
	}
	last := frames[len(frames)-1]["params"].(map[string]any)["update"].(map[string]any)
	meta := last["_meta"].(map[string]any)[BeehiveMetaNamespace].(map[string]any)
	if meta["terminalQuiescenceExpected"] != false || meta["outcome"] != string(BeehiveError) {
		t.Fatalf("meta=%#v", meta)
	}
}
