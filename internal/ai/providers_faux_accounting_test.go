package ai

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestFauxUsageSerializesContext(t *testing.T) {
	var rawBlock types.UserContentBlock
	if err := json.Unmarshal([]byte(`{"type":"other","text":"hello"}`), &rawBlock); err != nil {
		t.Fatal(err)
	}
	system := "s"
	cases := []struct {
		name   string
		ctx    Context
		prompt string
		usage  types.Usage
	}{
		{"no system prompt", Context{Messages: []types.Message{{Role: "user", User: &types.UserMessage{Content: types.UserContent{Text: "abc"}}}}}, "user:abc", types.Usage{Input: 2, Output: 1, CacheWrite: 2, TotalTokens: 5}},
		{"raw-shaped tool text", Context{SystemPrompt: &system, Messages: []types.Message{{Role: "toolResult", ToolResult: &types.ToolResultMessage{ToolName: "x", Content: []types.UserContentBlock{rawBlock}}}}}, "system:s\n\ntoolResult:x\nhello", types.Usage{Input: 7, Output: 1, CacheWrite: 7, TotalTokens: 15}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			session := "test"
			state := &fauxState{promptCache: map[string]string{}}
			message := FauxAssistantTextMessage("ok", FauxAssistantMessageOptions{})
			got := estimateFauxUsage(message, tc.ctx, &StreamOptions{SessionID: &session}, state)
			if prompt := state.promptCache[session]; prompt != tc.prompt {
				t.Errorf("prompt = %q, want %q", prompt, tc.prompt)
			}
			if got.Usage != tc.usage {
				t.Errorf("usage = %+v, want %+v", got.Usage, tc.usage)
			}
		})
	}
}
