package daemon

import (
	"context"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/core"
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
	for key, want := range map[string]string{"sessionId": `"s1"`, "id": `"s1"`, "lifecycle": `"live"`, "cwd": `"/work"`, "activity": `"idle"`, "isSessionActive": "false", "isStreaming": "false", "isCompacting": "false", "attachedClients": "0", "hasRegisteredHeartbeat": "true"} {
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
	s, root, _, agentDir, sessionsDir, rootFile, childFile := newPassivationFixture(t)
	appendPassivationSpawn(t, agentDir, sessionsDir, "sub-9", rootFile, childFile)
	addPassivationRoot(s, root, "root-persisted", "root-active", rootFile)
	queue := subscribeDeltaTestClient(t, s, "roster", true)
	childSummary := passivationChildSummary(t, "sub-9", "child-persisted", "child-active", rootFile, childFile)
	oldWorker := "w-old"
	entry := s.WriteRosterSummary(childSummary, &oldWorker)
	if got := takeDeltaPush(t, queue); len(got.Changed) != 1 || got.Changed[0].AgentID != entry.AgentID {
		t.Fatalf("initial child write = %#v", got)
	}
	s.PassivateRosterWorker(context.Background(), oldWorker, false)
	if got := takeDeltaPush(t, queue); len(got.Changed) != 1 || got.Changed[0].AgentID != entry.AgentID || got.Changed[0].WorkerID != nil {
		t.Fatalf("passivation write = %#v", got)
	}
	var resumedFields map[string]json.RawMessage
	if err := json.Unmarshal(childSummary, &resumedFields); err != nil {
		t.Fatal(err)
	}
	resumedFields["activeSessionId"] = json.RawMessage(`"resumed-active"`)
	resumedFields["activity"] = json.RawMessage(`"idle"`)
	resumedFields["isSessionActive"] = json.RawMessage("false")
	resumedFields["isStreaming"] = json.RawMessage("false")
	resumedFields["isCompacting"] = json.RawMessage("false")
	resumedFields["model"] = deltaTestJSON(t, map[string]string{"provider": "resumed", "modelId": "rm"})
	resumedSummary, err := json.Marshal(resumedFields)
	if err != nil {
		t.Fatal(err)
	}
	newWorker := "w-resumed"
	resumed := s.WriteRosterSummary(resumedSummary, &newWorker)
	push := takeDeltaPush(t, queue)
	if len(push.Changed) != 1 || push.Changed[0].AgentID != entry.AgentID || push.Changed[0].WorkerID == nil || *push.Changed[0].WorkerID != newWorker {
		t.Fatalf("re-registration push = %#v", push)
	}
	if resumed.AgentID != entry.AgentID || resumed.Status != "idle" || len(s.roster.Entries()) != 2 {
		t.Fatalf("re-registration row=%#v roster=%#v", resumed, s.roster.Entries())
	}
	var actual map[string]json.RawMessage
	if err := json.Unmarshal(resumed.Summary, &actual); err != nil {
		t.Fatal(err)
	}
	var model map[string]string
	if err := json.Unmarshal(actual["model"], &model); err != nil {
		t.Fatal(err)
	}
	if model["provider"] != "resumed" || model["modelId"] != "rm" {
		t.Fatalf("stale passive summary remained: %s", resumed.Summary)
	}
}

func TestRosterSubscribeReturnsOnlyExistingInMemoryRows(t *testing.T) {
	s, root, _, agentDir, sessionsDir, rootFile, childFile := newPassivationFixture(t)
	appendPassivationSpawn(t, agentDir, sessionsDir, "sub-9", rootFile, childFile)
	queue := subscribeDeltaTestClient(t, s, "roster", true)
	workerID := root.WorkerID
	summary := deltaTestJSON(t, map[string]any{
		"id": "root-persisted", "sessionId": "root-persisted", "activeSessionId": "root-active",
		"sessionFile": rootFile, "runtimeKind": "top-level", "lifecycle": "live", "activity": "idle",
	})
	s.WriteRosterSummary(summary, &workerID)
	firstPush := takeDeltaPush(t, queue)
	if len(firstPush.Changed) != 1 {
		t.Fatalf("initial root write = %#v", firstPush)
	}
	first := s.HandleRosterSubscribe("one", "roster_subscribe")
	second := s.HandleRosterSubscribe("two", "roster_subscribe")
	if !first.Success || !second.Success {
		t.Fatalf("subscribe responses = %#v / %#v", first, second)
	}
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
		t.Fatalf("snapshot should contain just the preexisting row despite a readable ledger child: %s err=%v", data["roster"], err)
	}
	assertNoDeltaPush(t, queue)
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

func TestFamilyEdgesDropsStaleChildren(t *testing.T) {
	root := t.TempDir()
	agentDir := filepath.Join(root, "agent")
	sessionsDir := filepath.Join(root, "sessions")
	transcripts, err := core.TranscriptsForHome(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"root", "moved-child"} {
		header := `{"type":"session","id":"` + id + `","timestamp":"t","cwd":"/"}`
		if err := transcripts.Create(context.Background(), id, header); err != nil {
			t.Fatal(err)
		}
	}
	ledger := NewRLMChildLedger(agentDir, sessionsDir)
	for _, record := range []map[string]any{
		{"op": "spawn", "at": "now", "childId": "moved", "parent": filepath.Join(sessionsDir, "root.jsonl"), "child": filepath.Join(sessionsDir, "moved-child.jsonl"), "depth": 1, "name": "moved"},
		{"op": "spawn", "at": "now", "childId": "stale", "parent": filepath.Join(sessionsDir, "root.jsonl"), "child": "/old/gone.jsonl", "depth": 1, "name": "stale"},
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
