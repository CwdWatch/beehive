package ai

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/types"
	"testing"
)

func TestEventStreamOrdersEventsAndResolvesTerminal(t *testing.T) {
	w, s := NewAssistantMessageEventStream()
	msg := InitialAssistantMessage("test", "test", "model")
	raw, _ := json.Marshal(map[string]any{"type": "done", "reason": "stop", "message": msg})
	w.Push(types.AssistantMessageEvent{Type: "start"})
	w.Push(types.AssistantMessageEvent{Type: "done", Raw: raw})
	got := s.Collect()
	if len(got) != 2 || got[0].Type != "start" || got[1].Type != "done" {
		t.Fatalf("events=%v", got)
	}
	if s.Result() == nil {
		t.Fatal("terminal message not resolved")
	}
	w.Push(types.AssistantMessageEvent{Type: "error"})
	if w.IsDone() != true {
		t.Fatal("writer should remain done")
	}
}

func TestEventStreamTerminalWakesAllWaiters(t *testing.T) {
	w, s := NewAssistantMessageEventStream()
	// Capture the notification while the stream is open, as concurrent readers do.
	s.shared.mu.Lock()
	notify := s.shared.state.notify
	s.shared.mu.Unlock()
	msg := InitialAssistantMessage("test", "test", "model")
	w.End(&msg)
	for i := 0; i < 2; i++ {
		select {
		case <-notify:
		default:
			t.Fatal("terminal event did not wake every waiter")
		}
	}
	if s.Result() == nil {
		t.Fatal("terminal message not resolved")
	}
}
