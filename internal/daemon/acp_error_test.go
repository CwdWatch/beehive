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

func TestAcpStaticErrorEnvelopesMatchRust(t *testing.T) {
	state := NewAcpDaemonState(AcpDaemonBinding{})
	state.AcpReserveSessionSlot()
	sink := make(AcpFrameSink, 1)
	AcpHandleIncoming(Incoming{Request: true, ID: 6, Method: "unknown/method"}, "", state, nil, sink)
	want := map[string]any{"jsonrpc": "2.0", "id": 6, "error": map[string]any{"code": METHOD_NOT_FOUND, "message": "\"Method not found\": unknown/method", "data": map[string]any{"method": "unknown/method"}}}
	if got := <-sink; !reflect.DeepEqual(got, want) {
		t.Fatalf("unknown method: got %#v, want %#v", got, want)
	}
	AcpHandleSessionNew(5, nil, state, nil, sink)
	want = map[string]any{"jsonrpc": "2.0", "id": 5, "error": map[string]any{"code": INTERNAL_ERROR, "message": "Internal error", "data": map[string]any{"details": "beehive ACP mode hosts one session per connection; start another beehive process for a second session"}}}
	if got := <-sink; !reflect.DeepEqual(got, want) {
		t.Fatalf("occupied session: got %#v, want %#v", got, want)
	}
}
