package types

import (
	"encoding/json"
	"testing"
)

func TestEstimateTokensToolCallArguments(t *testing.T) {
	tests := []struct {
		name, message string
		want          uint64
	}{
		{"large integer", `{"role":"assistant","content":[{"type":"toolCall","name":"go","arguments":{"count":9999999999999999}}]}`, 7},
		{"html", `{"role":"assistant","content":[{"type":"toolCall","name":"x","arguments":{"s":"<"}}]}`, 3},
		{"unicode separator", `{"role":"assistant","content":[{"type":"toolCall","name":"x","arguments":{"s":"\u2028"}}]}`, 3},
		{"literal escape", `{"role":"assistant","content":[{"type":"toolCall","name":"x","arguments":{"s":"\\u2028"}}]}`, 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := EstimateTokens(json.RawMessage(tt.message)); got != tt.want {
				t.Fatalf("EstimateTokens() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestCalculateContextTokensUsesUnsignedIntegerJSONValues(t *testing.T) {
	for _, tt := range []struct {
		usage string
		want  uint64
	}{
		{`{"totalTokens":1.5,"input":7}`, 7},
		{`{"totalTokens":1.0,"input":7}`, 7},
		{`{"input":2.9,"output":3}`, 3},
		{`{"totalTokens":9007199254740993}`, 9007199254740993},
	} {
		if got := CalculateContextTokens(json.RawMessage(tt.usage)); got != tt.want {
			t.Errorf("CalculateContextTokens(%s) = %d, want %d", tt.usage, got, tt.want)
		}
	}
}
