package models

import "testing"

func TestIsModelCompat(t *testing.T) {
	cases := []struct {
		api    string
		compat map[string]any
		want   bool
	}{
		{"gemini", nil, true}, {"openai-completions", map[string]any{"supportsStore": true, "thinkingFormat": "zai"}, true}, {"openai-completions", map[string]any{"supportsStore": "yes"}, false}, {"openai-responses", map[string]any{"supportsStore": true}, false}, {"anthropic-messages", map[string]any{"requiresThinkingSignature": false}, true},
		{"openai-completions", map[string]any{"openRouterRouting": map[string]any{"data_collection": "deny", "order": []any{"a"}, "max_price": map[string]any{"prompt": 1.5}, "preferred_min_throughput": map[string]any{"p50": uint64(10)}}}, true},
		{"openai-completions", map[string]any{"openRouterRouting": map[string]any{"data_collection": "maybe"}}, false},
		{"openai-completions", map[string]any{"vercelGatewayRouting": map[string]any{"only": []any{"a"}, "order": []any{}}}, true},
	}
	for _, tc := range cases {
		if got := IsModelCompat(tc.api, tc.compat); got != tc.want {
			t.Errorf("IsModelCompat(%q,%#v)=%v want %v", tc.api, tc.compat, got, tc.want)
		}
	}
}
