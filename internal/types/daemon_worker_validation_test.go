package types

import (
	"encoding/json"
	"testing"
)

func TestWorkerUnionFieldTypesAreValidated(t *testing.T) {
	for _, raw := range []string{
		`{"type":"worker_auth","token":"t","supervisorGeneration":"g","supervisorPid":"1","supervisorSocketPath":"/s"}`,
		`{"type":"worker_subscribe","activeSessionId":"s","capabilities":["ok",2]}`,
		`{"type":"worker_deliver_message","targetActiveSessionId":"s","message":"m","sender":{},"priority":4}`,
		`{"type":"worker_register_peer_transport","grant":{"grantId":"g"}}`,
	} {
		var command DaemonWorkerCommand
		if err := json.Unmarshal([]byte(raw), &command); err == nil {
			t.Fatalf("accepted invalid worker command %s", raw)
		}
	}
}

func TestWorkerRosterAndPeerFieldTypesAreValidated(t *testing.T) {
	var roster DaemonWorkerRosterOutbound
	if err := json.Unmarshal([]byte(`{"type":"roster_delta","entries":[],"removedAgentIds":[2]}`), &roster); err == nil {
		t.Fatal("accepted non-string removed agent id")
	}
	var peer DaemonPeerCommand
	if err := json.Unmarshal([]byte(`{"type":"peer_auth","grantId":"g","token":2,"workerInstanceId":"w","purpose":"p"}`), &peer); err == nil {
		t.Fatal("accepted non-string peer token")
	}
}
