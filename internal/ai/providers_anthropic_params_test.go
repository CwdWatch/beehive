package ai

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestAnthropicMetadataUserIDMustBeString(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		want      any
	}{
		{"null", `null`, nil},
		{"string", `"user-123"`, map[string]any{"user_id": "user-123"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := &AnthropicOptions{Base: StreamOptions{Metadata: map[string]json.RawMessage{"user_id": json.RawMessage(tc.raw)}}}
			params := buildParams(anthropicModelForParams("claude-test"), Context{}, false, options, nil)
			if got := params["metadata"]; !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("metadata = %#v, want %#v", got, tc.want)
			}
		})
	}
}
