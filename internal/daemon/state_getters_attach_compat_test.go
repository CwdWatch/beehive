package daemon

import (
	"encoding/json"
	"testing"
)

func TestAttachConnectionStateOmitsAbsentHeartbeat(t *testing.T) {
	got := assembleConnectionState(ConnectionStateInputs{Values: map[string]json.RawMessage{"activeSessionId": json.RawMessage(`"active"`)}})
	if _, ok := got["heartbeat"]; ok {
		t.Fatalf("absent heartbeat must be omitted: %s", got["heartbeat"])
	}
}
