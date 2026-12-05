package types

import (
	"encoding/json"
	"testing"
)

func TestDaemonOutboundFieldTypesAreValidated(t *testing.T) {
	for _, raw := range []string{
		`{"type":"session_list_progress","command":"list","loaded":"1","total":2}`,
		`{"type":"session_replaced","activeSessionId":"s","state":{},"messages":[2]}`,
		`{"type":"daemon_closing","reason":"unknown"}`,
		`{"type":"session_snapshot_begin","activeSessionId":"s","snapshotId":"x","snapshot":{},"messageCount":1,"targetChunkBytes":"100"}`,
	} {
		var outbound DaemonOutbound
		if err := json.Unmarshal([]byte(raw), &outbound); err == nil {
			t.Fatalf("accepted invalid outbound %s", raw)
		}
	}
}
