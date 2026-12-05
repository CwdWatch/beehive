package daemon

import (
	"encoding/json"
	"testing"
)

func TestAuthenticateWorkerPayloadRequiresSupervisorIdentity(t *testing.T) {
	config := WorkerConfig{Token: "secret", WorkerInstanceID: "worker-1"}
	valid := json.RawMessage(`{"token":"secret","supervisorGeneration":"g1","supervisorPid":123,"supervisorSocketPath":"/tmp/sock","workerInstanceId":"worker-1"}`)
	if err := AuthenticateWorkerPayload(config, valid); err != nil {
		t.Fatal(err)
	}
	for _, payload := range []string{
		`{"token":"secret","supervisorGeneration":null,"supervisorPid":123,"supervisorSocketPath":"/tmp/sock"}`,
		`{"token":"secret","supervisorGeneration":"g1","supervisorPid":0,"supervisorSocketPath":"/tmp/sock"}`,
		`{"token":"secret","supervisorGeneration":"g1","supervisorPid":123,"supervisorSocketPath":null}`,
		`{"token":"bad","supervisorGeneration":"g1","supervisorPid":123,"supervisorSocketPath":"/tmp/sock"}`,
		`{"token":"secret","supervisorGeneration":"g1","supervisorPid":123,"supervisorSocketPath":"/tmp/sock","workerInstanceId":"other"}`,
	} {
		if err := AuthenticateWorkerPayload(config, json.RawMessage(payload)); err == nil {
			t.Fatalf("accepted %s", payload)
		}
	}
}
