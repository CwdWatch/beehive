package daemon

import (
	"encoding/json"
	"testing"
)

func TestParsePromptSessionCommand(t *testing.T) {
	c := ParsePromptSessionCommand("/goal status")
	if c == nil || c.Name != "goal" || c.Args != "status" {
		t.Fatalf("command: %#v", c)
	}
	if ParsePromptSessionCommand("/model") != nil || ParsePromptSessionCommand("plain prompt") != nil {
		t.Fatal("non-session command parsed")
	}
}
func TestCustomMessageValue(t *testing.T) {
	b := CustomMessageValue(map[string]any{"customType": "session_slash_command_result"})
	var row map[string]any
	if err := json.Unmarshal(b, &row); err != nil || row["role"] != "custom" {
		t.Fatalf("row=%s err=%v", b, err)
	}
}
