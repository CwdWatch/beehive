package core

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestSerializeConversationNormalizesToolArguments(t *testing.T) {
	raw := json.RawMessage(`{"role":"assistant","content":[{"type":"toolCall","id":"1","name":"python_repl","arguments":{"code":"x < 2", "options": {"z": [ 1, 2 ], "a": "ok"}}}]}`)
	got := SerializeConversation([]types.AgentMessage{{Role: "assistant", Raw: raw}})
	want := `[Assistant tool calls]: #1 python_repl(code="x < 2", options={"a":"ok","z":[1,2]})`
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
