package ai

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestAnthropicOpaqueContentCanonicalText(t *testing.T) {
	block := UserContentBlock{Type: "custom", Raw: json.RawMessage(`{ "z": 1, "type": "custom", "a": "x" }`)}
	wantText := `{"z":1,"type":"custom","a":"x"}`
	wantBlock := map[string]any{"type": "text", "text": wantText}
	if got := convertAnthropicBlocksArray([]UserContentBlock{block}); !reflect.DeepEqual(got, []any{wantBlock}) {
		t.Errorf("user blocks = %#v, want %#v", got, []any{wantBlock})
	}
	if got := convertContentBlocks([]UserContentBlock{block}); got != wantText {
		t.Errorf("tool text = %#v, want %q", got, wantText)
	}
	image := UserContentBlock{Type: "image", MimeType: "image/png", Data: "AA=="}
	want := []any{wantBlock, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": "AA=="}}}
	if got := convertContentBlocks([]UserContentBlock{block, image}); !reflect.DeepEqual(got, want) {
		t.Errorf("tool blocks = %#v, want %#v", got, want)
	}
}

func TestAnthropicRawUserBlockProjection(t *testing.T) {
	var blocks []UserContentBlock
	err := json.Unmarshal([]byte(`[{"type":"custom","text":"hello","data":"ignored","mimeType":"image/png"},{"type":"custom","data":"AA==","mimeType":"image/png"},{"type":"custom","text":"  "},{"type":"custom","value":1}]`), &blocks)
	if err != nil {
		t.Fatal(err)
	}
	context := Context{Messages: []types.Message{{Role: "user", User: &types.UserMessage{Content: types.UserContent{Blocks: blocks}}}}}
	got := ConvertMessages(&context, &Model{ID: "claude", Provider: "anthropic"}, false, nil)
	want := []any{map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "text", "text": "hello"},
		map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": "AA=="}},
		map[string]any{"type": "text", "text": `{"type":"custom","value":1}`},
	}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestNormalizeAnthropicToolCallID(t *testing.T) {
	if got := normalizeToolCallID("abc:汉"); got != "abc__" {
		t.Fatal(got)
	}
	if got := normalizeToolCallID(" a"); got != "_a" {
		t.Fatal(got)
	}
	if got := normalizeToolCallID("0123456789012345678901234567890123456789012345678901234567890123456789"); len(got) != 64 {
		t.Fatalf("len=%d", len(got))
	}
}
func TestMapAnthropicStopReason(t *testing.T) {
	for reason, want := range map[string]StopReason{"end_turn": types.StopReasonStop, "pause_turn": types.StopReasonStop, "stop_sequence": types.StopReasonStop, "max_tokens": types.StopReasonLength, "tool_use": types.StopReasonToolUse, "refusal": types.StopReasonError, "sensitive": types.StopReasonError} {
		got, err := mapStopReason(reason)
		if err != nil || got != want {
			t.Fatalf("%s: %v %v", reason, got, err)
		}
	}
	if _, err := mapStopReason("unknown"); err == nil {
		t.Fatal("unknown stop reason accepted")
	}
}
