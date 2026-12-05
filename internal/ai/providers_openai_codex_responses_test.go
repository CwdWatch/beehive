package ai

import (
	"reflect"
	"testing"
)

func TestBuildCodexRequestBodyMatchesProviderGuidanceAndTailShape(t *testing.T) {
	input := []any{map[string]any{"role": "user", "content": "hello"}}
	body := BuildCodexRequestBody("gpt-6.2-astra", "guidance", input, map[string]any{"cacheable_guidance": true, "tail_context": "note", "reasoning_effort": "high"})
	if body["instructions"] != "" {
		t.Fatalf("cacheable instructions = %#v", body["instructions"])
	}
	want := []any{input[0], map[string]any{"role": "developer", "content": "note"}}
	if !reflect.DeepEqual(body["input"], want) {
		t.Fatalf("input = %#v; want %#v", body["input"], want)
	}
	if !reflect.DeepEqual(input, []any{map[string]any{"role": "user", "content": "hello"}}) {
		t.Fatalf("input was mutated: %#v", input)
	}
	if !reflect.DeepEqual(body["reasoning"], map[string]any{"effort": "high", "summary": "auto"}) {
		t.Fatalf("reasoning = %#v", body["reasoning"])
	}
}

func TestCodexVisibleEventClassifier(t *testing.T) {
	for _, typ := range []string{"response.completed", "response.done", "response.incomplete", "response.output_item.added", "response.reasoning_summary_text.delta", "response.content_part.added", "response.refusal.delta", "response.function_call_arguments.delta"} {
		if !IsCodexVisibleResponseEvent(typ) {
			t.Errorf("%s should be visible", typ)
		}
	}
	for _, typ := range []string{"response.created", "response.in_progress", "codex.response.metadata", "error"} {
		if IsCodexVisibleResponseEvent(typ) {
			t.Errorf("%s should be internal", typ)
		}
	}
}
