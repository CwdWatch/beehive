package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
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

func TestFamilyEdgesResolvesMovedEndpointsAndDropsStaleChildren(t *testing.T) {
	root := t.TempDir()
	agentDir := filepath.Join(root, "agent")
	sessionsDir := filepath.Join(root, "sessions")
	if err := os.MkdirAll(sessionsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"root.jsonl", "moved-child.jsonl"} {
		if err := os.WriteFile(filepath.Join(sessionsDir, name), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ledger := NewRLMChildLedger(agentDir, sessionsDir)
	for _, record := range []map[string]any{
		{"op": "spawn", "at": "now", "childId": "moved", "parent": "/old/root.jsonl", "child": "/old/moved-child.jsonl", "depth": 1, "name": "moved"},
		{"op": "spawn", "at": "now", "childId": "stale", "parent": "/old/root.jsonl", "child": "/old/gone.jsonl", "depth": 1, "name": "stale"},
	} {
		if err := ledger.Append(record); err != nil {
			t.Fatal(err)
		}
	}
	edges, err := ledger.FamilyEdges([]string{filepath.Join(sessionsDir, "root.jsonl")})
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 1 || edges[0].ChildID != "moved" || edges[0].Child != CanonicalSessionPath(filepath.Join(sessionsDir, "moved-child.jsonl")) {
		t.Fatalf("live family edges=%+v", edges)
	}
	if ledger.EdgeIsLive("stale", "/old/gone.jsonl") {
		t.Fatal("missing endpoint was considered live")
	}
}
