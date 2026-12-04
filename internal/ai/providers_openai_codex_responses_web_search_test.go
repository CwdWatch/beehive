package ai

import "testing"

func TestRenderCodexSearchUsesCitedAnswerAndToolSources(t *testing.T) {
	items := []any{map[string]any{"type": "web_search_call", "status": "completed", "action": map[string]any{"type": "search", "sources": []any{map[string]any{"url": "https://example.org/second"}}}}, map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "Sourced result.", "annotations": []any{map[string]any{"type": "url_citation", "title": "Example", "url": "https://example.org/first"}}}, map[string]any{"type": "output_text", "text": "Uncited result.", "annotations": []any{}}}}}
	got, err := RenderCodexSearch(items, 2)
	if err != nil {
		t.Fatal(err)
	}
	want := "Sourced result.\n\nSources:\n- Example: https://example.org/first\n- https://example.org/second"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
func TestRenderCodexSearchRequiresLiveSearch(t *testing.T) {
	if _, err := RenderCodexSearch([]any{}, 2); err == nil {
		t.Fatal("expected live-search validation error")
	}
}
