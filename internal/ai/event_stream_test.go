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
