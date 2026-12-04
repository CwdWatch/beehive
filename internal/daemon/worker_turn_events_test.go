package daemon

import (
	"encoding/json"
	"testing"
)

func TestAutoRetryWireEventOptionalFields(t *testing.T) {
	model := "backup"
	raw := autoRetryStartEvent(1, 3, 20, "timeout", RetryStartReason{BackupModel: &model})
	var start map[string]any
	if json.Unmarshal(raw, &start) != nil || start["reason"] != "backup" || start["backupModel"] != "backup" {
		t.Fatalf("unexpected start event: %s", raw)
	}
	aborted := true
	end := autoRetryEndEvent(true, false, 2, nil, nil)
	var event map[string]any
	if json.Unmarshal(end, &event) != nil || event["aborted"] != aborted || event["finalError"] != nil {
		t.Fatalf("unexpected end event: %s", end)
	}
}
