package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestStoppedWorkerExitAllowsSavedDelete(t *testing.T) {
	s, worker, _, _, _, rootFile, _ := newPassivationFixture(t)
	command := exec.Command("sleep", "60")
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = command.Process.Kill(); _ = command.Wait() })
	worker.mu.Lock()
	worker.Descriptor.PID = uint64(command.Process.Pid)
	worker.Descriptor.ProcessStartID = nil
	worker.Descriptor.RecoveryJournalPath = ""
	worker.mu.Unlock()
	addPassivationRoot(s, worker, "root-persisted", "root-active", rootFile)
	epoch := worker.monitorGeneration.Claim()
	if err := s.persistStopTombstoneStop(t.Context(), worker, true); err != nil {
		t.Fatal(err)
	}
	s.finishPlainKillStop(t.Context(), worker, nil)
	if s.registry.Get(worker.WorkerID) != worker {
		t.Fatal("failed retirement removed worker")
	}
	if err := command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = command.Wait()
	currentEpoch := worker.monitorGeneration.Claim()
	HandleWorkerExit(t.Context(), s, worker, epoch, WorkerExitDecision{Action: WorkerExitIntentional})
	if s.registry.Get(worker.WorkerID) != worker {
		t.Fatal("superseded monitor retired worker")
	}
	replacement := NewResidentWorker(worker.WorkerID, WorkerDescriptor{}, "")
	s.registry.Insert(replacement)
	HandleWorkerExit(t.Context(), s, worker, currentEpoch, WorkerExitDecision{Action: WorkerExitIntentional})
	if s.registry.Get(worker.WorkerID) != replacement {
		t.Fatal("old monitor retired replacement")
	}
	s.registry.Insert(worker)
	HandleWorkerExit(t.Context(), s, worker, currentEpoch, WorkerExitDecision{Action: WorkerExitIntentional})
	payload := deltaTestJSON(t, map[string]any{"sessionPath": rootFile})
	request := clientCommandContext{ctx: t.Context(), envelope: ParsedDaemonCommand{ID: "delete", Type: "delete_saved_session"}, command: DaemonCommand{Type: "delete_saved_session", Payload: payload}}
	result, handled := s.executeSavedSessionClientCommand(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("delete result: %#v", result)
	}
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			OK bool `json:"ok"`
		} `json:"data"`
	}
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if !response.Success || !response.Data.OK {
		t.Fatalf("delete after exit: %s", result.Frames[0])
	}
}

func newPassivationFixture(t testing.TB) (*Supervisor, *ResidentWorker, string, string, string, string, string) {
	t.Helper()
	supervisor, root, dir := newDeltaTestSupervisor(t, "root-active", "root-persisted")
	agentDir := filepath.Join(dir, "agent")
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", agentDir)
	sessionsDir := filepath.Join(agentDir, "sessions")
	if err := os.MkdirAll(sessionsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	rootFile := filepath.Join(sessionsDir, "root-persisted.jsonl")
	childFile := filepath.Join(sessionsDir, "child-persisted.jsonl")
	writePassivationTranscript(t, rootFile, "root-persisted", "/the/root/cwd", nil, 0)
	writePassivationTranscript(t, childFile, "child-persisted", "/the/child/cwd", &rootFile, 1)
	root.mu.Lock()
	root.Descriptor.SessionFile = rootFile
	root.Descriptor.SessionDir = sessionsDir
	root.mu.Unlock()
	return supervisor, root, dir, agentDir, sessionsDir, rootFile, childFile
}

func writePassivationTranscript(t testing.TB, path, id, cwd string, parent *string, depth uint64) {
	t.Helper()
	header := map[string]any{"type": "session", "version": 3, "id": id, "timestamp": "2026-09-29T00:00:00.000Z", "cwd": cwd}
	if parent != nil {
		header["parentSession"] = *parent
	}
	if depth != 0 {
		header["rlmDepth"] = depth
	}
	rows := []any{
		header,
		map[string]any{"type": "model_change", "id": "model-1", "parentId": nil, "timestamp": "2026-09-29T00:00:00.100Z", "provider": "live", "modelId": "mock-1"},
		map[string]any{"type": "thinking_level_change", "id": "thinking-1", "parentId": "model-1", "timestamp": "2026-09-29T00:00:00.200Z", "thinkingLevel": "low"},
	}
	home, err := AgentDir()
	if err != nil {
		t.Fatal(err)
	}
	transcripts, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, row := range rows {
		encoded, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(encoded))
	}
	ref := core.SessionIDFromRef(path)
	if err := transcripts.Create(context.Background(), ref, lines[0]); err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Append(context.Background(), ref, lines[1:]...); err != nil {
		t.Fatal(err)
	}
}

func appendPassivationSpawn(t testing.TB, agentDir, sessionsDir, childID, parent, child string) *RLMChildLedger {
	t.Helper()
	ledger := NewRLMChildLedger(agentDir, sessionsDir)
	if err := ledger.AppendSpawn(RlmSpawnInput{ChildID: childID, Parent: parent, Child: child, Depth: 1, Name: childID}); err != nil {
		t.Fatal(err)
	}
	return ledger
}

func addPassivationRoot(s *Supervisor, resident *ResidentWorker, sessionID, activeID, rootFile string) AgentRosterEntry {
	workerID := resident.WorkerID
	row := deltaTestJSONNoT(map[string]any{
		"id": sessionID, "sessionId": sessionID, "activeSessionId": activeID,
		"activity": "idle", "isSessionActive": false, "isStreaming": false,
		"isCompacting": false, "sessionFile": rootFile, "cwd": "/the/root/cwd",
		"runtimeKind": "top-level", "lifecycle": "live",
	})
	s.rosterMu.Lock()
	entry := s.roster.WriteSummary(row, &workerID, nil)
	s.rosterMu.Unlock()
	s.PushRosterUpdate([]AgentRosterEntry{entry}, nil)
	return entry
}

func addPassivationRow(t testing.TB, s *Supervisor, summary json.RawMessage, workerID string) AgentRosterEntry {
	t.Helper()
	s.rosterMu.Lock()
	entry := s.roster.WriteSummary(summary, &workerID, nil)
	s.rosterMu.Unlock()
	s.PushRosterUpdate([]AgentRosterEntry{entry}, nil)
	return entry
}

func passivationChildSummary(t testing.TB, childID, sessionID, activeID, rootFile, childFile string) json.RawMessage {
	return deltaTestJSON(t, map[string]any{
		"id": activeID, "sessionId": sessionID, "activeSessionId": activeID,
		"sessionFile": childFile, "parentSessionPath": rootFile,
		"runtimeKind": "subagent", "rlmChildId": childID, "rlmDepth": 1,
		"activity": "working", "isSessionActive": true, "isStreaming": true,
		"isCompacting": true, "attachedClients": 2,
		"cwd": "/the/live/cwd", "thinkingLevel": "low",
		"model":     map[string]any{"id": "mock-1", "name": "Mock 1", "provider": "battery", "reasoning": true},
		"lifecycle": "live", "workerState": "ready", "workerPid": 4242,
		"hasRegisteredHeartbeat": true, "hasRegisteredCronJob": true,
		"hasActiveHeartbeat": true,
	})
}

func addPassivationResident(s *Supervisor, dir, sessionsDir, workerID, activeID, sessionID, sessionFile string) *ResidentWorker {
	instance := "instance-" + workerID
	descriptor := WorkerDescriptor{
		Version: 2, WorkerID: workerID, PID: 4242,
		SocketPath:           filepath.Join(dir, workerID+".sock"),
		RecoveryJournalPath:  filepath.Join(dir, workerID+"-recovery.jsonl"),
		SupervisorSocketPath: filepath.Join(dir, "daemon.sock"),
		AuthenticationToken:  "token-" + workerID,
		WorkerInstanceID:     &instance, RootActiveSessionID: activeID,
		RootSessionID: &sessionID, SessionFile: sessionFile, SessionDir: sessionsDir,
		Lifecycle: "ready",
	}
	resident := &ResidentWorker{WorkerID: workerID, Descriptor: descriptor, DescriptorPath: filepath.Join(dir, workerID+"-descriptor.json")}
	s.registry.Insert(resident)
	return resident
}

func appendPassivationUsage(t testing.TB, path string) {
	t.Helper()
	usage := map[string]any{
		"input": 60, "output": 6, "cacheRead": 0, "cacheWrite": 0, "totalTokens": 66,
		"cost": map[string]any{"input": 0.0, "output": 0.3, "cacheRead": 0.0, "cacheWrite": 0.0, "total": 0.3},
	}
	row := map[string]any{
		"type": "message", "id": "dm1a", "parentId": nil,
		"timestamp": "2026-09-29T00:00:02.100Z",
		"message":   map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "work complete"}}, "timestamp": 2100, "usage": usage},
	}
	encoded, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	home, err := AgentDir()
	if err != nil {
		t.Fatal(err)
	}
	transcripts, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Append(context.Background(), core.SessionIDFromRef(path), string(encoded)); err != nil {
		t.Fatal(err)
	}
}

func rosterSnapshotRows(t testing.TB, s *Supervisor) []AgentRosterEntry {
	t.Helper()
	response := s.HandleRosterSubscribe("snapshot", "roster_subscribe")
	if !response.Success {
		t.Fatalf("roster subscribe failed: %#v", response)
	}
	encoded, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Roster []AgentRosterEntry `json:"roster"`
	}
	if err := json.Unmarshal(encoded, &data); err != nil {
		t.Fatal(err)
	}
	return data.Roster
}

func TestPassivateAnchoredChildPreservesDisplayAndNormalizesModel(t *testing.T) {
	s, _, _, agentDir, sessionsDir, rootFile, childFile := newPassivationFixture(t)
	appendPassivationSpawn(t, agentDir, sessionsDir, "sub-9", rootFile, childFile)
	addPassivationRoot(s, s.registry.Get("w-delta"), "root-persisted", "root-active", rootFile)
	child := addPassivationRow(t, s, passivationChildSummary(t, "sub-9", "child-persisted", "child-active", rootFile, childFile), "w-child")
	queue := subscribeDeltaTestClient(t, s, "roster", true)
	s.PassivateRosterWorker(context.Background(), "w-child", false)
	frame := takeDeltaPush(t, queue)
	if len(frame.Changed) != 1 || len(frame.Removed) != 0 || frame.Changed[0].AgentID != child.AgentID {
		t.Fatalf("anchored passivation push = %#v", frame)
	}
	entry := frame.Changed[0]
	if entry.WorkerID != nil || entry.Status != "inactive" {
		t.Fatalf("passivated row ownership/status = %v/%q", entry.WorkerID, entry.Status)
	}
	var summary map[string]json.RawMessage
	if err := json.Unmarshal(entry.Summary, &summary); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"id": `"child-persisted"`, "activity": `"idle"`, "isSessionActive": "false", "isStreaming": "false", "isCompacting": "false", "attachedClients": "0", "cwd": `"/the/live/cwd"`, "thinkingLevel": `"low"`, "lifecycle": `"live"`, "hasRegisteredHeartbeat": "true", "hasRegisteredCronJob": "true"} {
		if string(summary[key]) != want {
			t.Errorf("%s=%s, want %s", key, summary[key], want)
		}
	}
	for _, key := range []string{"activeSessionId", "workerState", "workerPid", "hasActiveHeartbeat"} {
		if _, ok := summary[key]; ok {
			t.Errorf("transient field %s survived", key)
		}
	}
	var model map[string]string
	if err := json.Unmarshal(summary["model"], &model); err != nil {
		t.Fatal(err)
	}
	if model["provider"] != "battery" || model["modelId"] != "mock-1" {
		t.Fatalf("durable model descriptor = %#v", model)
	}
}

func TestPassivateDeletedChildBillsSpendToParent(t *testing.T) {
	s, _, _, agentDir, sessionsDir, rootFile, _ := newPassivationFixture(t)
	parent := addPassivationRoot(s, s.registry.Get("w-delta"), "root-persisted", "root-active", rootFile)
	artifact := filepath.Join(agentDir, "session-artifacts", "root-1", "sub-9", "sub-9.jsonl")
	if err := os.MkdirAll(filepath.Dir(artifact), 0o700); err != nil {
		t.Fatal(err)
	}
	writePassivationTranscript(t, artifact, "sub-9", "/the/deleted/cwd", &rootFile, 1)
	appendPassivationUsage(t, artifact)
	ledger := appendPassivationSpawn(t, agentDir, sessionsDir, "sub-9", rootFile, artifact)
	if err := ledger.AppendDelete("sub-9", artifact, RlmLedgerDeleteUser); err != nil {
		t.Fatal(err)
	}
	child := addPassivationRow(t, s, passivationChildSummary(t, "sub-9", "child-persisted", "child-active", rootFile, artifact), "w-child")
	queue := subscribeDeltaTestClient(t, s, "roster", true)
	s.PassivateRosterWorker(context.Background(), "w-child", false)
	frame := takeDeltaPush(t, queue)
	if len(frame.Changed) != 1 || frame.Changed[0].AgentID != parent.AgentID || len(frame.Removed) != 1 || frame.Removed[0] != child.AgentID {
		t.Fatalf("deleted-child settle push = %#v", frame)
	}
	var parentSummary map[string]json.RawMessage
	if err := json.Unmarshal(frame.Changed[0].Summary, &parentSummary); err != nil {
		t.Fatal(err)
	}
	var usage SessionUsageSummary
	if err := json.Unmarshal(parentSummary["deletedDescendantUsage"], &usage); err != nil {
		t.Fatal(err)
	}
	if usage.InputTokens != 60 || usage.OutputTokens != 6 || usage.Cost != 0.3 {
		t.Fatalf("deleted descendant usage = %#v", usage)
	}
}

func TestSavedDeleteWithoutRosterRowBillsParent(t *testing.T) {
	s, _, _, agentDir, sessionsDir, rootFile, _ := newPassivationFixture(t)
	parent := addPassivationRoot(s, s.registry.Get("w-delta"), "root-persisted", "root-active", rootFile)
	artifact := filepath.Join(agentDir, "session-artifacts", "root-1", "sub-9", "sub-9.jsonl")
	if err := os.MkdirAll(filepath.Dir(artifact), 0o700); err != nil {
		t.Fatal(err)
	}
	writePassivationTranscript(t, artifact, "sub-9", "/the/deleted/cwd", &rootFile, 1)
	appendPassivationUsage(t, artifact)
	appendPassivationSpawn(t, agentDir, sessionsDir, "sub-9", rootFile, artifact)
	queue := subscribeDeltaTestClient(t, s, "roster", true)
	request := clientCommandContext{
		ctx:      context.Background(),
		envelope: ParsedDaemonCommand{ID: "delete", Type: "delete_saved_session"},
		command:  DaemonCommand{Type: "delete_saved_session", Payload: deltaTestJSON(t, map[string]any{"sessionPath": artifact})},
		clientID: "client-1",
	}
	result, handled := s.executeSavedSessionClientCommand(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("saved delete result = %#v, handled=%v", result, handled)
	}
	var response map[string]any
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if response["success"] != true {
		t.Fatalf("saved delete response = %#v", response)
	}
	if _, err := os.Stat(artifact); !os.IsNotExist(err) {
		t.Fatalf("deleted transcript remains: stat err=%v", err)
	}
	frame := takeDeltaPush(t, queue)
	if len(frame.Changed) != 1 || frame.Changed[0].AgentID != parent.AgentID || len(frame.Removed) != 0 {
		t.Fatalf("saved-delete billing push = %#v", frame)
	}
	var parentSummary map[string]json.RawMessage
	if err := json.Unmarshal(frame.Changed[0].Summary, &parentSummary); err != nil {
		t.Fatal(err)
	}
	var usage SessionUsageSummary
	if err := json.Unmarshal(parentSummary["deletedDescendantUsage"], &usage); err != nil {
		t.Fatal(err)
	}
	if usage.InputTokens != 60 || usage.OutputTokens != 6 || usage.Cost != 0.3 {
		t.Fatalf("saved-delete usage = %#v", usage)
	}
}

func TestPassivationRemovesUnanchoredChildrenAndKeepsTopLevel(t *testing.T) {
	s, _, _, agentDir, sessionsDir, rootFile, childFile := newPassivationFixture(t)
	appendPassivationSpawn(t, agentDir, sessionsDir, "sub-deleted", rootFile, childFile)
	ledger := NewRLMChildLedger(agentDir, sessionsDir)
	if err := ledger.AppendDelete("sub-deleted", childFile, RlmLedgerDeleteUser); err != nil {
		t.Fatal(err)
	}
	orphanRoot := filepath.Join(sessionsDir, "orphan-root.jsonl")
	orphanChild := filepath.Join(sessionsDir, "sub-orphan.jsonl")
	writePassivationTranscript(t, orphanRoot, "orphan-root", "/orphan/root", nil, 0)
	writePassivationTranscript(t, orphanChild, "orphan-child", "/orphan/child", &orphanRoot, 1)
	appendPassivationSpawn(t, agentDir, sessionsDir, "sub-orphan", orphanRoot, orphanChild)
	deleted := addPassivationRow(t, s, passivationChildSummary(t, "sub-deleted", "deleted-session", "deleted-active", rootFile, childFile), "w-deleted")
	orphan := addPassivationRow(t, s, passivationChildSummary(t, "sub-orphan", "orphan-session", "orphan-active", orphanRoot, orphanChild), "w-orphan")
	topSummary := deltaTestJSON(t, map[string]any{
		"id": "top-active", "sessionId": "top-persisted", "activeSessionId": "top-active",
		"sessionFile": rootFile, "runtimeKind": "top-level", "lifecycle": "live",
		"activity": "working", "isSessionActive": true, "isStreaming": true,
		"workerState": "ready", "workerPid": 4242, "cwd": "/the/root/cwd",
	})
	top := addPassivationRow(t, s, topSummary, "w-top")
	queuedSummary := passivationChildSummary(t, "sub-queued", "queued-session", "queued-active", rootFile, childFile)
	var queuedFields map[string]json.RawMessage
	if err := json.Unmarshal(queuedSummary, &queuedFields); err != nil {
		t.Fatal(err)
	}
	queuedFields["rlmChildId"] = json.RawMessage(`"sub-queued"`)
	queuedFields["queuedChild"] = json.RawMessage("true")
	queuedFile := filepath.Join(sessionsDir, "sub-queued.jsonl")
	queuedFields["sessionFile"] = mustJSONForPassivation(t, queuedFile)
	writePassivationTranscript(t, queuedFile, "queued-session", "/the/queued/cwd", &rootFile, 1)
	appendPassivationSpawn(t, agentDir, sessionsDir, "sub-queued", rootFile, queuedFile)
	queued := addPassivationRow(t, s, mustJSONForPassivation(t, queuedFields), "w-queued")
	queue := subscribeDeltaTestClient(t, s, "roster", true)
	s.PassivateRosterWorker(context.Background(), "w-deleted", false)
	deletedPush := takeDeltaPush(t, queue)
	if len(deletedPush.Removed) != 1 || deletedPush.Removed[0] != deleted.AgentID {
		t.Fatalf("tombstoned child push = %#v", deletedPush)
	}
	s.PassivateRosterWorker(context.Background(), "w-orphan", false)
	orphanPush := takeDeltaPush(t, queue)
	if len(orphanPush.Removed) != 1 || orphanPush.Removed[0] != orphan.AgentID {
		t.Fatalf("orphan child push = %#v", orphanPush)
	}
	s.PassivateRosterWorker(context.Background(), "w-top", false)
	topPush := takeDeltaPush(t, queue)
	if len(topPush.Changed) != 1 || topPush.Changed[0].AgentID != top.AgentID || len(topPush.Removed) != 0 {
		t.Fatalf("top-level passivation push = %#v", topPush)
	}
	if topPush.Changed[0].WorkerID != nil || topPush.Changed[0].Status != "inactive" {
		t.Fatalf("top-level row not passivated: %#v", topPush.Changed[0])
	}
	var topAfter map[string]json.RawMessage
	if err := json.Unmarshal(topPush.Changed[0].Summary, &topAfter); err != nil {
		t.Fatal(err)
	}
	if _, ok := topAfter["activeSessionId"]; ok || string(topAfter["lifecycle"]) != `"live"` {
		t.Fatalf("top-level durable/live fields = %s", topPush.Changed[0].Summary)
	}
	s.PassivateRosterWorker(context.Background(), "w-queued", true)
	queuedPush := takeDeltaPush(t, queue)
	if len(queuedPush.Removed) != 1 || queuedPush.Removed[0] != queued.AgentID {
		t.Fatalf("queued/ephemeral row push = %#v", queuedPush)
	}
	s.PassivateRosterWorker(context.Background(), "w-none", false)
	assertNoDeltaPush(t, queue)
	s.rosterMu.Lock()
	defer s.rosterMu.Unlock()
	if s.roster.Get(top.AgentID) == nil || s.roster.Get(deleted.AgentID) != nil || s.roster.Get(orphan.AgentID) != nil || s.roster.Get(queued.AgentID) != nil {
		t.Fatal("later stop sweep changed the passivated top-level row or retained a removed child")
	}
}

func TestStopPrunesSeededFamilyAfterRootLoss(t *testing.T) {
	s, root, dir, agentDir, sessionsDir, rootFile, childFile := newPassivationFixture(t)
	survivorRoot := filepath.Join(sessionsDir, "root-2.jsonl")
	survivorChild := filepath.Join(sessionsDir, "sub-live.jsonl")
	writePassivationTranscript(t, survivorRoot, "survivor-persisted", "/the/survivor/cwd", nil, 0)
	writePassivationTranscript(t, survivorChild, "survivor-child", "/the/survivor/child", &survivorRoot, 1)
	survivor := addPassivationResident(s, dir, sessionsDir, "w-survivor", "survivor-active", "survivor-persisted", survivorRoot)
	appendPassivationSpawn(t, agentDir, sessionsDir, "sub-9", rootFile, childFile)
	appendPassivationSpawn(t, agentDir, sessionsDir, "sub-live", survivorRoot, survivorChild)
	rootRow := addPassivationRoot(s, root, "root-persisted", "root-active", rootFile)
	s.rosterMu.Lock()
	_ = s.roster.WriteSummary(deltaTestJSON(t, map[string]any{"id": "survivor-persisted", "sessionId": "survivor-persisted", "activeSessionId": "survivor-active", "activity": "idle", "sessionFile": survivorRoot, "runtimeKind": "top-level"}), &survivor.WorkerID, nil)
	s.rosterMu.Unlock()
	s.SeedRosterLedger(context.Background())
	var orphanID, survivorID string
	s.rosterMu.Lock()
	for _, row := range s.roster.Entries() {
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(row.Summary, &fields)
		var childID string
		_ = json.Unmarshal(fields["rlmChildId"], &childID)
		if childID == "sub-9" {
			orphanID = row.AgentID
		}
		if childID == "sub-live" {
			survivorID = row.AgentID
		}
	}
	s.rosterMu.Unlock()
	if orphanID == "" || survivorID == "" {
		t.Fatalf("seeded rows missing: orphan=%q survivor=%q", orphanID, survivorID)
	}
	queue := subscribeDeltaTestClient(t, s, "roster", true)
	s.registry.Remove(root.WorkerID)
	s.PassivateRosterWorker(context.Background(), root.WorkerID, false)
	frame := takeDeltaPush(t, queue)
	if len(frame.Removed) != 1 || frame.Removed[0] != orphanID {
		t.Fatalf("root-loss removal push = %#v", frame)
	}
	s.rosterMu.Lock()
	defer s.rosterMu.Unlock()
	if s.roster.Get(orphanID) != nil || s.roster.Get(survivorID) == nil || s.roster.Get(rootRow.AgentID) == nil {
		t.Fatal("root-loss sweep removed the wrong family or top-level row")
	}
}

func TestFirstRosterSnapshotIsCleanAfterThreeHundredSeededRowsLoseRoot(t *testing.T) {
	s, root, _, agentDir, sessionsDir, rootFile, _ := newPassivationFixture(t)
	for i := 0; i < 300; i++ {
		childID := fmt.Sprintf("sub-flash-%d", i)
		childFile := filepath.Join(sessionsDir, childID+".jsonl")
		writePassivationTranscript(t, childFile, "persisted-"+childID, "/the/flash/cwd", &rootFile, 1)
		appendPassivationSpawn(t, agentDir, sessionsDir, childID, rootFile, childFile)
	}
	s.SeedRosterLedger(context.Background())
	if rows := rosterSnapshotRows(t, s); len(rows) != 300 {
		t.Fatalf("resident root snapshot has %d seeded rows, want 300", len(rows))
	}
	s.registry.Remove(root.WorkerID)
	s.PassivateRosterWorker(context.Background(), root.WorkerID, false)
	if rows := rosterSnapshotRows(t, s); len(rows) != 0 {
		t.Fatalf("first snapshot behind departed family retained %d rows", len(rows))
	}
}

func TestRosterSummaryRewritesBroadcastOnlyChangesAndRebaseBaseline(t *testing.T) {
	s, root, _, _, _, rootFile, _ := newPassivationFixture(t)
	queue := subscribeDeltaTestClient(t, s, "roster", true)
	workerID := root.WorkerID
	write := func(model string) {
		summary := deltaTestJSON(t, map[string]any{
			"id": "root-persisted", "sessionId": "root-persisted", "activeSessionId": "root-active",
			"sessionFile": rootFile, "runtimeKind": "top-level", "lifecycle": "live", "activity": "idle",
			"model": model,
		})
		s.WriteRosterSummary(summary, &workerID)
	}
	write("initial-model")
	first := takeDeltaPush(t, queue)
	if len(first.Changed) != 1 || len(first.Removed) != 0 {
		t.Fatalf("initial summary push = %#v", first)
	}
	write("initial-model")
	assertNoDeltaPush(t, queue)
	write("changed-model")
	changed := takeDeltaPush(t, queue)
	if len(changed.Changed) != 1 || len(changed.Removed) != 0 {
		t.Fatalf("changed summary push = %#v", changed)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(changed.Changed[0].Summary, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["model"]) != `"changed-model"` {
		t.Fatalf("changed push summary model = %s", fields["model"])
	}
	write("changed-model")
	assertNoDeltaPush(t, queue)
}

func mustJSONForPassivation(t testing.TB, value any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func deltaTestJSONNoT(value any) json.RawMessage {
	encoded, _ := json.Marshal(value)
	return encoded
}

func TestPassivateNullChildIDAsTopLevel(t *testing.T) {
	s, _, _, _, _, rootFile, _ := newPassivationFixture(t)
	summary := deltaTestJSON(t, map[string]any{
		"id": "root-active", "sessionId": "root-persisted", "activeSessionId": "root-active",
		"sessionFile": rootFile, "rlmChildId": nil, "isSessionActive": true,
	})
	row := addPassivationRow(t, s, summary, "w-child")
	s.PassivateRosterWorker(context.Background(), "w-child", false)
	s.rosterMu.Lock()
	got := s.roster.Get(row.AgentID)
	s.rosterMu.Unlock()
	if got == nil || got.WorkerID != nil || got.Status != "inactive" {
		t.Fatalf("null child ID must passivate as a top-level row: %#v", got)
	}
}
