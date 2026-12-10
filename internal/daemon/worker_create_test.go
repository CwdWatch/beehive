package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

type reopenFixtureEngine struct{ SessionEngine }

func (reopenFixtureEngine) SetQueueModes(string, string) {}

func TestWorkerCreateRecordsBusyOnceWithoutRequiringJournal(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		dir := t.TempDir()
		path := filepath.Join(dir, "recovery.jsonl")
		home := dir
		if blocked {
			home = filepath.Join(dir, "blocked")
			if err := os.WriteFile(home, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		worker := NewWorker(WorkerConfig{AgentDir: home, ActiveSessionID: "create", RecoveryJournalPath: path}, reopenFixtureEngine{})
		payload, err := json.Marshal(map[string]any{"cwd": dir, "noSession": true})
		if err != nil {
			t.Fatal(err)
		}
		if reply := worker.HandleCreate(context.Background(), payload); !reply.Success {
			t.Errorf("create with journal blocked=%v: %s", blocked, responseError(reply))
			continue
		}
		if blocked {
			continue
		}
		journal, err := OpenWorkerRecoveryJournal(home, path)
		if err != nil {
			t.Fatal(err)
		}
		records := journal.GetLatest()
		if len(records) != 1 || !records[0].Busy || records[0].Operation != "create" || records[0].ActiveSessionID != "create" {
			t.Errorf("expected one busy create record, got %+v", records)
		}
	}
}

func TestWorkerCreateRestoresScopedModels(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "saved.jsonl")
	payload, err := json.Marshal(map[string]string{"sessionPath": path, "cwd": dir})
	if err != nil {
		t.Fatal(err)
	}
	first := NewWorker(WorkerConfig{AgentDir: dir, ActiveSessionID: "first-scope"}, reopenFixtureEngine{})
	if reply := first.HandleCreate(context.Background(), payload); !reply.Success {
		t.Fatal(responseError(reply))
	}
	const scope = `[{"model":{"provider":"p","id":"m"},"thinkingLevel":"high"}]`
	if reply := first.HandleSetScopedModels(json.RawMessage(`{"scopedModels":` + scope + `}`)); !reply.Success {
		t.Fatal(responseError(reply))
	}
	first.sessionLease.Release()
	second := NewWorker(WorkerConfig{AgentDir: dir, ActiveSessionID: "second-scope"}, reopenFixtureEngine{})
	if reply := second.HandleCreate(context.Background(), payload); !reply.Success {
		t.Fatal(responseError(reply))
	}
	t.Cleanup(second.sessionLease.Release)
	got, _ := json.Marshal(second.Snapshot().ScopedModels)
	if string(got) != scope {
		t.Fatalf("restored scoped models = %s", got)
	}
}

func TestWorkerCreateRestoresAutoCompaction(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "saved.jsonl")
	payload, err := json.Marshal(map[string]string{"sessionPath": path, "cwd": dir})
	if err != nil {
		t.Fatal(err)
	}
	first := NewWorker(WorkerConfig{AgentDir: dir, ActiveSessionID: "first"}, reopenFixtureEngine{})
	if reply := first.HandleCreate(context.Background(), payload); !reply.Success {
		t.Fatal(responseError(reply))
	}
	if reply := first.HandleSetAutoCompaction(json.RawMessage(`{"enabled":false}`)); !reply.Success {
		t.Fatal(responseError(reply))
	}
	first.sessionLease.Release()
	second := NewWorker(WorkerConfig{AgentDir: dir, ActiveSessionID: "second"}, reopenFixtureEngine{})
	if reply := second.HandleCreate(context.Background(), payload); !reply.Success {
		t.Fatal(responseError(reply))
	}
	t.Cleanup(second.sessionLease.Release)
	if second.Snapshot().AutoCompactionEnabled {
		t.Fatal("auto-compaction was re-enabled after reopen")
	}
}

func TestWorkerCreateRestoresSavedCWD(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "saved.jsonl")
	store := NewSessionFile(dir, nil, 0)
	store.Path = path
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	changed := t.TempDir()
	if _, err := store.PersistEntry("cwd_change", sessionEntryFields(map[string]string{"cwd": changed}), NowISO()); err != nil {
		t.Fatal(err)
	}
	if info, ok := ReadSessionInfo(path); !ok || info.Cwd != changed {
		t.Fatalf("session listing cwd = %q, found %v; want %q", info.Cwd, ok, changed)
	}
	worker := NewWorker(WorkerConfig{AgentDir: dir, ActiveSessionID: "reopen-cwd"}, reopenFixtureEngine{})
	payload, err := json.Marshal(map[string]string{"sessionPath": path, "cwd": dir})
	if err != nil {
		t.Fatal(err)
	}
	if reply := worker.HandleCreate(context.Background(), payload); !reply.Success {
		t.Fatal(responseError(reply))
	}
	t.Cleanup(worker.sessionLease.Release)
	if got := worker.Snapshot().CWD; got != changed {
		t.Fatalf("restored cwd = %q, want %q", got, changed)
	}
}

func TestWorkerCreateReturnsStructuredLeaseConflict(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "saved.jsonl")
	lease, err := AcquireRuntimeSessionLease(path, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	payload, err := json.Marshal(map[string]string{"sessionPath": path})
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{AgentDir: dir}, reopenFixtureEngine{})
	reply := worker.HandleCreate(context.Background(), payload)
	var wire types.DaemonResponse
	if err := json.Unmarshal(marshalDaemonResponse(reply), &wire); err != nil {
		t.Fatal(err)
	}
	if wire.Success || wire.Command != "create" || wire.ErrorInfo == nil || wire.ErrorInfo.Code != "session_already_active" || wire.ErrorInfo.SessionPath == nil || *wire.ErrorInfo.SessionPath != CanonicalSessionPath(path) {
		t.Fatalf("create response = %+v", wire)
	}
}

func TestWorkerCreateValidatesResourceListsBeforeOpening(t *testing.T) {
	for _, field := range []string{`"skills":null`, `"appendSystemPrompt":[null]`, `"promptTemplates":false`} {
		worker := NewWorker(WorkerConfig{AgentDir: t.TempDir(), ActiveSessionID: "resources"}, reopenFixtureEngine{})
		payload := json.RawMessage(`{"noSession":true,` + field + `}`)
		reply := worker.HandleCreate(context.Background(), payload)
		if reply.Success || reply.Error == nil || !strings.HasPrefix(*reply.Error, "Invalid create config:") || worker.Snapshot().Created {
			t.Errorf("create with %s: %+v", field, reply)
		}
	}
}

func TestWorkerCreateRepairsDamagedTranscriptBeforeOpening(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "resume.jsonl")
	const header = `{"type":"session","version":3,"id":"fixture","cwd":"/","timestamp":"t"}` + "\n"
	const root = `{"type":"message","id":"root","parentId":null,"timestamp":"t","message":{"role":"user","content":"first","timestamp":1}}` + "\n"
	const salvaged = `{"type":"message","id":"salvaged","parentId":"root","timestamp":"t","message":{"role":"user","content":"second","timestamp":2}}` + "\n"
	original := header + root + "\x00\x00" + salvaged + `{"type":"message","id":"torn`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0640); err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{AgentDir: dir, ActiveSessionID: "reopen"}, reopenFixtureEngine{})
	encoded, err := json.Marshal(map[string]string{"cwd": dir, "sessionPath": path})
	if err != nil {
		t.Fatal(err)
	}
	if reply := worker.HandleCreate(context.Background(), encoded); !reply.Success {
		t.Fatal(responseError(reply))
	}
	t.Cleanup(worker.sessionLease.Release)
	store := worker.Snapshot().Store
	t.Cleanup(store.ClearWindowView)
	if _, ok := store.Entry("salvaged"); !ok {
		t.Fatal("reopen did not recover the valid message after the zero-filled prefix")
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.HasPrefix(string(data), header+root+salvaged) || strings.Contains(string(data), "torn") {
		t.Fatalf("unexpected repaired data: %q (%v)", data, err)
	}
	backups, err := filepath.Glob(path + ".pre-rewrite-*")
	if err != nil || len(backups) != 1 {
		t.Fatalf("repair backups = %v (%v)", backups, err)
	}
	backup, err := os.ReadFile(backups[0])
	if err != nil || string(backup) != original {
		t.Fatalf("backup did not preserve original bytes: %q (%v)", backup, err)
	}
	for name, mode := range map[string]os.FileMode{path: 0600, backups[0]: 0640} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != mode {
			t.Fatalf("%s mode = %o, want %o", name, got, mode)
		}
	}
}

func TestWorkerReplacementRetainsConfiguredChildScript(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_KERNEL_PYTHON", filepath.Join(dir, "unused-python"))
	engine, err := NewAgentSessionEngine(AgentEngineConfig{AgentDir: dir, CWD: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	worker := NewWorker(WorkerConfig{AgentDir: dir, ActiveSessionID: "active"}, engine)
	const script = "fixture-child-script"
	payload, err := json.Marshal(map[string]any{"cwd": dir, "sessionDir": dir, "noSession": true, "childScript": script})
	if err != nil {
		t.Fatal(err)
	}
	if result := worker.HandleCreate(t.Context(), payload); !result.Success {
		t.Fatal(responseError(result))
	}
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Store = NewSessionFile(dir, nil, 0)
	})
	if err := worker.RefreshReplacedSessionState(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := engine.BuildWiring().ChildScript; got == nil || *got != script {
		t.Fatalf("replacement did not retain configured child script: %v", got)
	}
}

func TestWorkerCreatePublishesChildFamilyIdentity(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	worker := NewWorker(WorkerConfig{AgentDir: dir, ActiveSessionID: "child"}, engine)
	parentPath := filepath.Join(dir, "parent.jsonl")
	payload, err := json.Marshal(map[string]any{
		"cwd": dir, "sessionDir": dir, "rlmDepth": 1, "parentSessionPath": parentPath,
		"runtimeMetadata": map[string]string{
			"kind": "subagent", "rlmChildId": "sub-child", "parentActiveSessionId": "parent", "parentSessionId": "parent-durable",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result := worker.HandleCreate(context.Background(), payload); !result.Success {
		t.Fatal(responseError(result))
	}
	got := FamilyIdentityFromSummary(engine.SessionSummary(), "child")
	want := FamilyIdentity{
		ActiveSessionID: "child", SessionID: got.SessionID, SessionFile: got.SessionFile,
		ParentActiveSessionID: "parent", ParentSessionID: "parent-durable", ParentSessionPath: parentPath, RLMDepth: 1,
	}
	if got != want {
		t.Fatalf("family identity = %+v, want %+v", got, want)
	}
}

func TestReseedCreateRLMChildrenFromLiveLedger(t *testing.T) {
	agentDir, sessionsDir := t.TempDir(), t.TempDir()
	socket := filepath.Join(agentDir, "supervisor.sock")
	if err := os.MkdirAll(DescriptorDir(agentDir, socket), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := PersistSupervisorConfig(filepath.Join(DescriptorDir(agentDir, socket), SupervisorConfigFileName), PersistedSupervisorConfig{Version: 1, SocketPath: socket, DefaultSessionDir: &sessionsDir}); err != nil {
		t.Fatal(err)
	}
	parentFile, childFile := filepath.Join(sessionsDir, "parent.jsonl"), filepath.Join(sessionsDir, "child-a.jsonl")
	ledger := NewRLMChildLedger(agentDir, sessionsDir)
	if err := ledger.Append(map[string]any{"op": "spawn", "childId": "sub-a", "parent": parentFile, "child": childFile, "depth": 1, "name": "worker", "at": "now"}); err != nil {
		t.Fatal(err)
	}
	if err := ledger.Append(map[string]any{"op": "spawn", "childId": "sub-b", "parent": parentFile, "child": filepath.Join(sessionsDir, "child-b.jsonl"), "depth": 1, "name": "finished", "at": "now"}); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteRLMSubagentDisplay(RLMSubagentDisplayEntry{Type: "rlm_subagent", ChildID: "sub-a", SessionName: "worker", SessionDir: sessionsDir, SessionFile: childFile, Status: "running"}); err != nil {
		t.Fatal(err)
	}
	engine := &AgentSessionEngine{config: AgentEngineConfig{AgentDir: agentDir, SupervisorLink: &SupervisorLinkConfig{SocketPath: socket}}, children: NewSupervisorChildSessions(nil, "", "", "")}
	reseedCreateRLMChildren(engine, parentFile)
	children := engine.children.List()
	if len(children) != 2 || children[0].ChildID != "sub-a" || children[0].SessionName != "worker" || children[0].State.Status() != "error" || children[1].ChildID != "sub-b" || children[1].State.Status() != "done" {
		t.Fatalf("reseeded children = %#v", children)
	}
}

func TestCreateModelPatternsDistinguishesArrayFromFallback(t *testing.T) {
	dir := t.TempDir()
	settings := core.CreateSettingsManager(dir, dir)
	configured := []string{"configured:model"}
	if err := settings.SetEnabledModels(&configured); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		wire string
		want []string
	}{
		{"", configured},
		{`null`, configured},
		{`{}`, configured},
		{`[]`, []string{}},
		{`["provider/one",4,null,"","provider/two"]`, []string{"provider/one", "", "provider/two"}},
	} {
		fields := map[string]json.RawMessage{}
		if tc.wire != "" {
			fields["models"] = json.RawMessage(tc.wire)
		}
		if got := createModelPatterns(fields, settings); !slices.Equal(got, tc.want) {
			t.Errorf("models %q: patterns = %#v, want %#v", tc.wire, got, tc.want)
		}
	}
}

func TestCreateContextTreeChildSnapshotsUseLiveRoster(t *testing.T) {
	childFile := filepath.Join(t.TempDir(), "session.jsonl")
	snapshots := createContextTreeChildSnapshots("/agent", []ChildRecord{{ChildID: "sub-a", SessionName: "worker", State: RunningRunState(), SessionFile: &childFile}})
	if len(snapshots) != 1 || snapshots[0]["id"] != "sub-a" || snapshots[0]["label"] != "worker" || snapshots[0]["status"] != "running" || snapshots[0]["sessionDir"] != filepath.Dir(childFile) {
		t.Fatalf("unexpected child snapshot: %#v", snapshots)
	}
}

func TestInterruptedCompactionDisclosureIsIdempotent(t *testing.T) {
	store := NewSessionFile("/tmp", nil, 0)
	raw := json.RawMessage(`{"reason":"requested","declaredAt":"2026-01-01T00:00:00Z"}`)
	requested, persisted := persistInterruptedCompaction(store, raw)
	if !requested || !persisted || len(store.LoadedEntries()) != 1 {
		t.Fatalf("first disclosure: requested=%v persisted=%v entries=%d", requested, persisted, len(store.LoadedEntries()))
	}
	requested, persisted = persistInterruptedCompaction(store, raw)
	if !requested || !persisted || len(store.LoadedEntries()) != 1 {
		t.Fatalf("duplicate disclosure: requested=%v persisted=%v entries=%d", requested, persisted, len(store.LoadedEntries()))
	}
	requested, persisted = persistInterruptedCompaction(store, json.RawMessage(`{"reason":"unknown"}`))
	if !requested || !persisted || len(store.LoadedEntries()) != 1 {
		t.Fatalf("invalid disclosure: requested=%v persisted=%v entries=%d", requested, persisted, len(store.LoadedEntries()))
	}
}

func TestPrepareCreateRequestServiceTier(t *testing.T) {
	request, err := PrepareCreateRequest(json.RawMessage(`{"serviceTier":"flex"}`), t.TempDir())
	if err != nil || request.ServiceTier == nil || *request.ServiceTier != types.ServiceTierFlex {
		t.Fatalf("service tier request = %#v, err=%v", request.ServiceTier, err)
	}
	if _, err := PrepareCreateRequest(json.RawMessage(`{"serviceTier":"unknown"}`), t.TempDir()); err == nil {
		t.Fatal("unknown service tier was accepted")
	}
}

func TestEffectiveCreateServiceTierRestorePrecedence(t *testing.T) {
	configured := types.ServiceTierPriority
	if got := effectiveCreateServiceTier(configured, nil, nil); got != configured {
		t.Fatalf("configured tier = %q", got)
	}
	restored := types.ServiceTierDefault
	if got := effectiveCreateServiceTier(configured, &restored, nil); got != restored {
		t.Fatalf("restored tier = %q", got)
	}
	requested := types.ServiceTierFlex
	if got := effectiveCreateServiceTier(configured, &restored, &requested); got != requested {
		t.Fatalf("requested tier = %q", got)
	}
}

func TestCreatePayloadRLMDepth(t *testing.T) {
	depth, max, err := CreatePayloadRLMDepth([]byte(`{"rlmDepth":2,"rlmMaxDepth":8}`))
	if err != nil || *depth != 2 || *max != 8 {
		t.Fatalf("got %v %v %v", depth, max, err)
	}
	if _, _, err = CreatePayloadRLMDepth([]byte(`{"rlmDepth":-1}`)); err == nil {
		t.Fatal("negative depth accepted")
	}
	if _, _, err = CreatePayloadRLMDepth([]byte(`{"rlmDepth":4294967296}`)); err == nil {
		t.Fatal("overflow depth accepted")
	}
}

func TestPrepareCreateRequestValidationAndRuntimeIdentity(t *testing.T) {
	req, err := PrepareCreateRequest([]byte(`{"cwd":"/work","sessionDir":"/sessions","thinking":"high","rlmDepth":2,"runtimeMetadata":{"kind":"subagent","rlmChildId":"sub-x","parentSessionId":"parent","factory":{}}}`), "/agent")
	if err != nil {
		t.Fatal(err)
	}
	if req.CWD != "/work" || req.SessionDir != "/sessions" || req.RLMChildID == nil || *req.RLMChildID != "sub-x" || req.ParentSessionID == nil || *req.ParentSessionID != "parent" || !req.FactoryChild || req.RLMDepth == nil || *req.RLMDepth != 2 {
		t.Fatalf("unexpected request: %+v", req)
	}
	if req.SemanticSpawn == nil || req.SemanticSpawn.ParentSessionID == nil || *req.SemanticSpawn.ParentSessionID != "parent" {
		t.Fatalf("subagent semantic spawn origin missing: %+v", req.SemanticSpawn)
	}
	nullFactory, err := PrepareCreateRequest([]byte(`{"runtimeMetadata":{"factory":null}}`), "/agent")
	if err != nil || !nullFactory.FactoryChild {
		t.Fatalf("factory presence was not preserved: request=%+v err=%v", nullFactory, err)
	}
	for _, payload := range []string{`{"thinking":"bogus"}`, `{"thinking":4}`, `{"noSession":true,"sessionPath":"/tmp/session"}`, `{"rlmDepth":-1}`} {
		if _, err := PrepareCreateRequest([]byte(payload), "/agent"); err == nil {
			t.Errorf("accepted invalid payload %s", payload)
		}
	}
}

func TestPrepareCreateDistinguishesNullFromEmptyStrings(t *testing.T) {
	t.Setenv(SessionDirEnv, "")
	dir := t.TempDir()
	req, err := PrepareCreateRequest(json.RawMessage(`{"noSession":true,"cwd":null,"sessionPath":null,"sessionDir":null,"model":null,"name":null}`), dir)
	if err != nil || req.CWD != "/" || req.SessionDir != filepath.Join(dir, "sessions") || req.SessionPath != nil || req.FlaggedModel || req.Name != nil {
		t.Fatalf("create with null options = %+v (%v)", req, err)
	}
	req, err = PrepareCreateRequest(json.RawMessage(`{"cwd":"","model":"","name":""}`), dir)
	if err != nil || req.CWD != "" || !req.FlaggedModel || req.Name == nil || *req.Name != "" {
		t.Fatalf("create with empty strings = %+v (%v)", req, err)
	}
}

func TestWorkerServerCapabilitiesGateFactoryLane(t *testing.T) {
	dir := t.TempDir()
	enabled := workerServerCapabilities(dir)
	if slices.Contains(enabled, "factory_activity") {
		t.Fatal("factory lane enabled without opt-in")
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"factory":{"enabled":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	enabled = workerServerCapabilities(dir)
	if !slices.Contains(enabled, "factory_activity") {
		t.Fatal("factory lane missing when enabled")
	}
}

func TestFactoryActivityGraphFallbackWithoutKernel(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	setCreatedForTest(worker)
	input, err := ParseFactoryActivityInput(json.RawMessage(`{"action":"graph","runId":false,"timeoutMs":"invalid"}`))
	if err != nil || input.RunID != nil || input.TimeoutMS != nil {
		t.Fatalf("optional wrong-typed fields should be ignored: input=%+v err=%v", input, err)
	}
	response := worker.HandleFactoryActivity(context.Background(), json.RawMessage(`{"action":"graph"}`))
	if !response.Success {
		t.Fatalf("kernel-less graph should succeed: %+v", response)
	}
	data, ok := response.Data.(map[string]any)
	if !ok || data["factorySpecs"] != 0 {
		t.Fatalf("unexpected graph fallback: %#v", response.Data)
	}
	if runs, ok := data["runs"].([]any); !ok || len(runs) != 0 {
		t.Fatalf("expected empty runs: %#v", data["runs"])
	}
}

func TestCreateCommitsCoreOnSessionLoop(t *testing.T) {
	dir := t.TempDir()
	w := NewWorker(WorkerConfig{AgentDir: dir, ActiveSessionID: "create"}, reopenFixtureEngine{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	loopCtx, stopLoop := context.WithCancel(context.Background())
	loop := newSessionLoopWithPublisher(loopCtx, w.Core, w.publishCore)
	w.sessionMu.Lock()
	w.sessionLoop, w.sessionCancel = loop, stopLoop
	w.sessionMu.Unlock()
	_, releaseLoop := w.acquireSessionLoop()
	defer releaseLoop()
	started, release, held := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() { held <- loop.Do(ctx, func(*SessionCore) error { close(started); <-release; return nil }) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("loop command did not start")
	}
	payload, err := json.Marshal(map[string]any{"cwd": dir, "noSession": true})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan DaemonResponse, 1)
	go func() { done <- w.HandleCreate(ctx, payload) }()
	var response DaemonResponse
	var early bool
	select {
	case response = <-done:
		early = true
	case <-time.After(2 * time.Second):
	}
	close(release)
	if err := <-held; err != nil {
		t.Fatal(err)
	}
	if !early {
		select {
		case response = <-done:
		case <-ctx.Done():
			t.Fatal("create did not complete")
		}
	}
	if early {
		t.Fatal("create committed the core outside the session loop")
	}
	if !response.Success {
		t.Fatalf("create failed: %#v", response)
	}
	if !w.coreSnapshot().Created {
		t.Fatal("created state was not published")
	}
}

func TestCreateRejectsShutdownBeforeCommit(t *testing.T) {
	dir := t.TempDir()
	w := NewWorker(WorkerConfig{AgentDir: dir, ActiveSessionID: "create"}, reopenFixtureEngine{})
	w.mutateCoreForTest(t, func(core *SessionCore) {
		core.ShutdownRequested = true
	})
	payload, err := json.Marshal(map[string]any{"cwd": dir, "noSession": true})
	if err != nil {
		t.Fatal(err)
	}
	if response := w.HandleCreate(context.Background(), payload); response.Success {
		t.Fatal("create succeeded after shutdown was requested")
	}
}
