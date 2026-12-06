package daemon

import (
	"reflect"
	"testing"
)

func TestAcpTurnFailureUsesClassifiedTransportOnly(t *testing.T) {
	for _, tc := range []struct {
		failure   string
		kind      string
		category  string
		retryable bool
	}{
		{"the daemon reported a connection error locally", "other", "other", false},
		{"stream_drop", "model_transport", "network", true},
	} {
		got := AcpTurnFailureError(1, tc.failure, "turn failed")
		want := map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{
			"code": INTERNAL_ERROR, "message": "Internal error", "data": map[string]any{
				"details": "turn failed", "kind": tc.kind, "category": tc.category, "retryable": tc.retryable,
			},
		}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %#v, want %#v", tc.failure, got, want)
		}
	}
}
