package daemon

import (
	"encoding/json"
	"testing"
	"time"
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

func TestWorkerPeerGrantIsBoundAndSingleUse(t *testing.T) {
	worker := NewWorker(WorkerConfig{WorkerInstanceID: "w1", ActiveSessionID: "s1"}, nil)
	worker.Core.Created = true
	expiry := time.Now().Add(10 * time.Second).UTC().Format(time.RFC3339Nano)
	grant := PeerGrant{GrantID: "grant-1", Token: "token-1", WorkerInstanceID: "w1", ActiveSessionID: "s1", Purpose: PeerPurposeSessionClient, ExpiresAt: expiry, IssuerGeneration: "g1"}
	if err := worker.RegisterPeerGrant(grant, "g1"); err != nil {
		t.Fatal(err)
	}
	payload := json.RawMessage(`{"grantId":"grant-1","token":"token-1","workerInstanceId":"w1","purpose":"session_client"}`)
	got, err := worker.AuthenticatePeerPayload(payload)
	if err != nil || got.GrantID != grant.GrantID {
		t.Fatalf("auth %v %v", got, err)
	}
	if _, err := worker.AuthenticatePeerPayload(payload); err == nil {
		t.Fatal("peer grant was reusable")
	}
}
