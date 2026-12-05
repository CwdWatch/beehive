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

func TestPassivatedSummaryKeepsOnlyTrueRegistrationMarks(t *testing.T) {
	source := json.RawMessage(`{"sessionId":"persisted-id","activeSessionId":"active","activity":"working","hasRegisteredHeartbeat":true,"hasRegisteredCronJob":true,"hasActiveHeartbeat":true,"hasRunningRlmChildren":true,"isBashRunning":true,"isRunningTools":true,"workerState":"ready","workerPid":42,"model":{"provider":"p","modelId":"m"}}`)
	result, err := PassivatedSummary(source)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(result, &got); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"id": `"persisted-id"`, "activity": `"idle"`, "hasRegisteredHeartbeat": `true`, "hasRegisteredCronJob": `true`, "model": `{"provider":"p","modelId":"m"}`} {
		if string(got[key]) != want {
			t.Errorf("%s=%s, want %s", key, got[key], want)
		}
	}
	for _, key := range []string{"activeSessionId", "hasActiveHeartbeat", "hasRunningRlmChildren", "isBashRunning", "isRunningTools", "workerState", "workerPid"} {
		if _, ok := got[key]; ok {
			t.Errorf("live field %s survived", key)
		}
	}
}

func TestReregistrationReplacesPassivatedRosterRow(t *testing.T) {
	roster := NewAgentRoster()
	worker := "w-old"
	passive := json.RawMessage(`{"sessionId":"s1","sessionFile":"/tmp/s1.jsonl","activity":"idle","isStreaming":false,"isSessionActive":false,"model":{"provider":"old","modelId":"old-model"}}`)
	roster.WriteSummary(passive, &worker, nil)
	settled, err := PassivatedSummary(passive)
	if err != nil {
		t.Fatal(err)
	}
	roster.WriteSummary(settled, nil, nil)
	resumed := json.RawMessage(`{"sessionId":"s1","sessionFile":"/tmp/s1.jsonl","activeSessionId":"a2","activity":"idle","isStreaming":false,"isSessionActive":false,"model":{"provider":"resumed","modelId":"rm"}}`)
	newWorker := "w-resumed"
	entry := roster.WriteSummary(resumed, &newWorker, nil)
	if entry.WorkerID == nil || *entry.WorkerID != newWorker || len(roster.Entries()) != 1 {
		t.Fatalf("re-registration did not replace prior row: %+v; entries=%+v", entry, roster.Entries())
	}
	if got := string(entry.Summary); !strings.Contains(got, `"provider":"resumed"`) || strings.Contains(got, `"provider":"old"`) {
		t.Fatalf("stale passive summary remained: %s", got)
	}
}

func TestRosterSubscribeReturnsOnlyExistingInMemoryRows(t *testing.T) {
	s := &Supervisor{roster: NewAgentRoster(), registry: NewSessionRegistry()}
	s.roster.WriteSummary(json.RawMessage(`{"sessionId":"root","sessionFile":"/tmp/root.jsonl"}`), nil, nil)
	first := s.HandleRosterSubscribe("one", "roster_subscribe")
	second := s.HandleRosterSubscribe("two", "roster_subscribe")
	firstData, err := json.Marshal(first.Data)
	if err != nil {
		t.Fatal(err)
	}
	secondData, err := json.Marshal(second.Data)
	if err != nil {
		t.Fatal(err)
	}
	if string(firstData) != string(secondData) {
		t.Fatalf("pure in-memory snapshot changed between subscribes: %s / %s", firstData, secondData)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(firstData, &data); err != nil {
		t.Fatal(err)
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(data["roster"], &rows); err != nil || len(rows) != 1 {
		t.Fatalf("snapshot should contain just the preexisting row: %s err=%v", data["roster"], err)
	}
}

func TestRosterRewriteDiffSuppressesIdenticalAndRebasesChangedRows(t *testing.T) {
	publication := &RosterPublication{}
	initial := json.RawMessage(`{"id":"root","model":"one"}`)
	if changed, _ := publication.Filter(map[string]json.RawMessage{"root": initial}, nil); len(changed) != 1 {
		t.Fatalf("initial row not published: %v", changed)
	}
	if changed, _ := publication.Filter(map[string]json.RawMessage{"root": initial}, nil); len(changed) != 0 {
		t.Fatalf("identical rewrite published: %v", changed)
	}
	updated := json.RawMessage(`{"id":"root","model":"two"}`)
	if changed, _ := publication.Filter(map[string]json.RawMessage{"root": updated}, nil); len(changed) != 1 {
		t.Fatalf("changed rewrite not published: %v", changed)
	}
	if changed, _ := publication.Filter(map[string]json.RawMessage{"root": updated}, nil); len(changed) != 0 {
		t.Fatalf("new form was not installed as diff baseline: %v", changed)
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
