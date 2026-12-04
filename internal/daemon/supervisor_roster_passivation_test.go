package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPassivatedSummaryRetainsDurableFieldsAndRegistrationMarks(t *testing.T) {
	source := json.RawMessage(`{"sessionId":"s1","id":"active","lifecycle":"live","cwd":"/work","hasRegisteredHeartbeat":true,"hasRegisteredCronJob":false,"hasActiveHeartbeat":true,"activeSessionId":"a1","directAttachedClients":2,"workerPid":42,"activity":"working","isSessionActive":true,"isStreaming":true,"isCompacting":true,"attachedClients":3,"model":{"provider":"p","id":"m"}}`)
	result, err := PassivatedSummary(source)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Index(string(result), `"sessionId"`) > strings.Index(string(result), `"id"`) {
		t.Fatal("existing key order was not preserved")
	}
	var got map[string]json.RawMessage
	if err = json.Unmarshal(result, &got); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"sessionId": "s1", "id": "s1", "lifecycle": "live", "cwd": "/work", "activity": "idle", "isSessionActive": "false", "isStreaming": "false", "isCompacting": "false", "attachedClients": "0", "hasRegisteredHeartbeat": "true"} {
		if string(got[key]) != want {
			t.Errorf("%s=%s, want %s", key, got[key], want)
		}
	}
	for _, key := range []string{"activeSessionId", "directAttachedClients", "hasActiveHeartbeat", "workerPid", "hasRegisteredCronJob"} {
		if _, ok := got[key]; ok {
			t.Errorf("transient field %s survived", key)
		}
	}
	var model map[string]string
	if err = json.Unmarshal(got["model"], &model); err != nil {
		t.Fatal(err)
	}
	if model["provider"] != "p" || model["modelId"] != "m" {
		t.Errorf("durable model=%v", model)
	}
}
