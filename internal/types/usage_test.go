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
