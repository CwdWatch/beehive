package daemon

import (
	"encoding/json"
	"testing"
)

func TestMessageTextJoinsTextBlocks(t *testing.T) {
	got := MessageText(json.RawMessage(`{"role":"user","content":[{"type":"text","text":"hello "},{"type":"image"},{"type":"text","text":"world"}]}`))
	if got != "hello  world" {
		t.Fatalf("MessageText()=%q", got)
	}
}
