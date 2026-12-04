package ai

import (
	"github.com/csmoke66/beehive/internal/types"
	"testing"
)

func TestContextOverflowClaims413AndExcludesThrottling(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{{"413 status code (no body)", true}, {"4131 tokens remaining", false}, {"Throttling error: Too many tokens", false}, {"payload too large", true}, {"prompt is too long", true}} {
		m := &types.AssistantMessage{StopReason: types.StopReasonError, ErrorMessage: &tc.text}
		if got := IsContextOverflow(m, nil); got != tc.want {
			t.Errorf("%q: got %v want %v", tc.text, got, tc.want)
		}
	}
}
func TestContextOverflowDetectsSilentAndLengthOverflow(t *testing.T) {
	window := uint64(100000)
	for _, tc := range []struct {
		reason types.StopReason
		usage  types.Usage
		want   bool
	}{{types.StopReasonStop, types.Usage{Input: 100001}, true}, {types.StopReasonLength, types.Usage{Input: 99500}, true}, {types.StopReasonLength, types.Usage{Input: 100, Output: 0}, false}} {
		m := &types.AssistantMessage{StopReason: tc.reason, Usage: tc.usage}
		if got := IsContextOverflow(m, &window); got != tc.want {
			t.Errorf("reason %s: got %v want %v", tc.reason, got, tc.want)
		}
	}
}
