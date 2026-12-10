package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestSwitchSessionReportsMissingStoredDirectory(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing")
	target := NewSessionFile(missing, nil, 0)
	target.Path = filepath.Join(dir, "saved.jsonl")
	if err := target.Rewrite(); err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{AgentDir: dir}, nil)
	current := NewSessionFile(dir, nil, 0)
	worker.Core.Store, worker.Core.CWD = current, dir
	setCreatedForTest(worker)
	payload, err := json.Marshal(map[string]string{"sessionPath": target.Path})
	if err != nil {
		t.Fatal(err)
	}
	reply := worker.HandleSwitchSession(context.Background(), payload)
	var wire struct {
		Success   bool
		ErrorInfo struct {
			Code  string
			Issue map[string]string
		}
	}
	line := marshalDaemonResponse(reply)
	if err := json.Unmarshal(line, &wire); err != nil || wire.Success || wire.ErrorInfo.Code != "missing_session_cwd" {
		t.Fatalf("missing directory response = %s (%v)", line, err)
	}
	issue := wire.ErrorInfo.Issue
	if issue["sessionFile"] != target.Path || issue["sessionCwd"] != missing || issue["fallbackCwd"] != dir {
		t.Fatalf("recovery issue = %v", issue)
	}
	if worker.Core.Store != current || worker.Core.CWD != dir {
		t.Fatal("failed switch changed the active session")
	}
}

func TestNavigationReportsActiveSession(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	t.Setenv(SessionLeasesEnabledEnv, "1")
	t.Setenv(SessionLeaseOwnerIDEnv, "holder")
	dir, agent := t.TempDir(), t.TempDir()
	target := "target"
	if err := os.WriteFile(filepath.Join(dir, "active"), []byte("active"), 0600); err != nil {
		t.Fatal(err)
	}
	lease, err := AcquireRuntimeSessionLease(target, agent)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lease.Release)
	input := filepath.Join(t.TempDir(), "target.jsonl")
	if err := os.WriteFile(input, []byte(`{"type":"session","id":"target","timestamp":"t","cwd":"/"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	current := NewSessionFile(dir, nil, 0)
	current.Path = filepath.Join(dir, "current.jsonl")
	worker := NewWorker(WorkerConfig{AgentDir: agent}, nil)
	worker.Core.Store, worker.Core.CWD = current, dir
	setCreatedForTest(worker)
	for _, tc := range []struct{ command, key, path string }{
		{"switch_session", "sessionPath", target},
		{"import_jsonl", "inputPath", input},
	} {
		t.Run(tc.command, func(t *testing.T) {
			payload, err := json.Marshal(map[string]string{tc.key: tc.path})
			if err != nil {
				t.Fatal(err)
			}
			var reply DaemonResponse
			if tc.command == "switch_session" {
				reply = worker.HandleSwitchSession(context.Background(), payload)
			} else {
				reply = worker.HandleImportJSONL(context.Background(), payload)
			}
			if reply.Success || reply.ErrorInfo == nil || reply.ErrorInfo.Code != "session_already_active" || reply.ErrorInfo.SessionPath == nil || *reply.ErrorInfo.SessionPath != CanonicalSessionPath(target) || reply.ErrorInfo.ActiveSessionID == nil || *reply.ErrorInfo.ActiveSessionID != "holder" {
				t.Fatalf("response = %s", marshalDaemonResponse(reply))
			}
			if worker.Core.Store != current {
				t.Fatal("failed navigation replaced current session")
			}
			got, err := os.ReadFile(filepath.Join(dir, "active"))
			if err != nil || string(got) != "active" {
				t.Fatalf("target changed: %q, %v", got, err)
			}
		})
	}
}

func TestSessionNavigationPrepareNewAndSwitch(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	cwd := t.TempDir()
	n := sessionNavigation{SessionDir: dir, CurrentCWD: cwd}
	fresh, err := n.prepareNewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.File.Header.CWD != cwd || fresh.File.Header.Version == nil || *fresh.File.Header.Version != 3 {
		t.Fatalf("header: %#v", fresh.File.Header)
	}
	switched, err := n.prepareSwitchSession(fresh.File.Path, nil)
	if err != nil || switched.File.Header.ID != fresh.File.Header.ID {
		t.Fatalf("switch=%#v err=%v", switched, err)
	}
	missing := filepath.Join(dir, "missing")
	if _, err = n.prepareSwitchSession(missing, nil); err == nil {
		t.Fatal("missing session accepted")
	}
}
func TestSwitchSessionUsesLatestSavedCWD(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	original, moved := t.TempDir(), t.TempDir()
	file := NewSessionFile(original, nil, 0)
	file.Path = filepath.Join(t.TempDir(), "session.jsonl")
	if err := file.Rewrite(); err != nil {
		t.Fatal(err)
	}
	if _, err := persistSessionCWD(file, moved, false, false); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(original); err != nil {
		t.Fatal(err)
	}
	nav := sessionNavigation{CurrentCWD: moved}
	target, err := nav.prepareSwitchSession(file.Path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if target.CWD == nil || *target.CWD != moved {
		t.Fatalf("reopened cwd = %v, want %s", target.CWD, moved)
	}
}

func TestSessionNavigationImportCopiesFile(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	cwd := t.TempDir()
	input := filepath.Join(t.TempDir(), "import.jsonl")
	src := sessionNavigation{SessionDir: dir, CurrentCWD: cwd}
	fresh, err := src.prepareNewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(input, mustSessionBytes(t, fresh.File), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := src.prepareImportJSONL(input, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.File.Path == input {
		t.Fatal("import was not copied")
	}
}
func TestImportDoesNotOverwriteLeasedSession(t *testing.T) {
	t.Setenv(SessionLeasesEnabledEnv, "1")
	t.Setenv(SessionLeaseOwnerIDEnv, "import-test")
	dir, agent := t.TempDir(), t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", agent)
	seedTranscriptRows(t, `{"type":"session","id":"import","timestamp":"original","cwd":"/"}`)
	input := filepath.Join(t.TempDir(), "import.jsonl")
	if err := os.WriteFile(input, []byte(`{"type":"session","id":"import","timestamp":"replacement","cwd":"/"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	lease, err := AcquireRuntimeSessionLease("import", agent)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	n := sessionNavigation{SessionDir: dir, AgentDir: agent}
	if _, err := n.prepareImportJSONL(input, nil); err == nil {
		t.Fatal("import into an active session succeeded")
	}
	store, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	header, err := store.Header(context.Background(), "import")
	if err != nil || !strings.Contains(header, `"timestamp":"original"`) {
		t.Fatalf("active session changed: %q, %v", header, err)
	}
}

func mustSessionBytes(t *testing.T, f *SessionFile) []byte {
	t.Helper()
	store, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	header, err := store.Header(context.Background(), f.SessionID())
	if err != nil {
		t.Fatal(err)
	}
	lines, _, err := store.Lines(context.Background(), f.SessionID(), 0)
	if err != nil {
		t.Fatal(err)
	}
	return []byte(strings.Join(append([]string{header}, lines...), "\n") + "\n")
}

type replacementHooks struct {
	calls []string
	fail  string
}

func (h *replacementHooks) step(name string) error {
	h.calls = append(h.calls, name)
	if h.fail == name {
		return os.ErrPermission
	}
	return nil
}
func (h *replacementHooks) PrimeSessionUsage(*SessionFile)      { h.calls = append(h.calls, "prime") }
func (h *replacementHooks) RestoreCompactionClock(*SessionFile) { h.calls = append(h.calls, "clock") }
func (h *replacementHooks) SetSessionFile(string)               { h.calls = append(h.calls, "setfile") }
func (h *replacementHooks) RetireSession() error                { return h.step("retire") }
func (h *replacementHooks) RebindCWD(string)                    { h.calls = append(h.calls, "cwd") }
func (h *replacementHooks) InstallSession(*SessionFile, *SessionLease) error {
	return h.step("install")
}
func (h *replacementHooks) RestoreSessionModel(string) error           { return h.step("model") }
func (h *replacementHooks) RebuildSessionContext([]SessionEntry) error { return h.step("rebuild") }
func (h *replacementHooks) RefreshSessionState() error                 { return h.step("refresh") }
func TestReplacementRefreshesAgentMessageIdentity(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{AgentDir: dir, CWD: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	engine.SetSessionSummary(map[string]any{"sessionId": "old", "sessionFile": "old.jsonl"})
	worker := NewWorker(WorkerConfig{AgentDir: dir, ActiveSessionID: "active"}, engine)
	worker.Core.CWD = dir
	replacement := NewSessionFile(dir, nil, 0)
	worker.Core.Store = replacement
	if err := worker.RefreshReplacedSessionState(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := FamilyIdentityFromSummary(engine.SessionSummary(), "active")
	want := FamilyIdentity{ActiveSessionID: "active", SessionID: replacement.SessionID()}
	if got != want {
		t.Fatalf("replacement identity = %+v, want %+v", got, want)
	}
}

func TestPrepareNewSessionKeepsMemoryOnlySession(t *testing.T) {
	cwd := t.TempDir()
	parent := filepath.Join(cwd, "parent.jsonl")
	navigation := sessionNavigation{CurrentCWD: cwd, RLMDepth: 2}
	target, err := navigation.prepareNewSession(&parent)
	if err != nil {
		t.Fatal(err)
	}
	if target.File.Path != "" || target.Lease != nil || target.File.SessionID() == "" {
		t.Fatalf("expected a fresh memory-only session, got %+v", target)
	}
	if target.File.Header.CWD != cwd || target.File.Header.RLMDepth == nil || *target.File.Header.RLMDepth != 2 || target.File.Header.ParentSession == nil || *target.File.Header.ParentSession != parent {
		t.Fatalf("wrong memory-only session header: %+v", target.File.Header)
	}
}

func TestFailedWorkerReplacementReleasesTargetLease(t *testing.T) {
	dir := t.TempDir()
	engine := &ScriptedEngine{} // This engine cannot tear down for replacement.
	worker := NewWorker(WorkerConfig{AgentDir: dir}, engine)
	current, err := AcquireRuntimeSessionLease(filepath.Join(dir, "current.jsonl"), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(current.Release)
	worker.sessionLease = current

	file := NewSessionFile(dir, nil, 0)
	file.Path = filepath.Join(dir, "target.jsonl")
	lease, err := AcquireRuntimeSessionLease(file.Path, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lease.Release)
	response := worker.runSessionReplacement(context.Background(), "switch_session", &preparedReplacement{File: file, Lease: lease})
	if response.Success {
		t.Fatal("replacement succeeded without teardown support")
	}
	if LiveLeaseOwnerFor(lease.home, lease.SessionPath) != nil {
		t.Fatal("target lease remained after failed replacement")
	}
	if LiveLeaseOwnerFor(current.home, current.SessionPath) == nil {
		t.Fatal("current session lost its lease")
	}
}

func TestRunSessionReplacementOrder(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	n := sessionNavigation{SessionDir: dir}
	target, err := n.prepareNewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	cwd := dir
	target.CWD = &cwd
	hooks := &replacementHooks{}
	if err = n.runReplacement(target, hooks); err != nil {
		t.Fatal(err)
	}
	want := []string{"retire", "cwd", "prime", "clock", "install", "setfile", "model", "rebuild", "refresh", "tier", "jobs", "prewarm", "roster", "started"}
	if len(hooks.calls) != len(want) {
		t.Fatalf("calls=%v", hooks.calls)
	}
	for i := range want {
		if hooks.calls[i] != want[i] {
			t.Fatalf("calls=%v", hooks.calls)
		}
	}
}
func TestPersistSessionCWD(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	n := sessionNavigation{SessionDir: dir}
	fresh, err := n.prepareNewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := persistSessionCWD(fresh.File, dir, false, false)
	if err != nil || got != dir {
		t.Fatalf("cwd=%q err=%v", got, err)
	}
	if _, err = persistSessionCWD(fresh.File, dir, true, false); err == nil {
		t.Fatal("busy session accepted cwd change")
	}
}

func (h *replacementHooks) ReseedServiceTierForReplacement() { h.calls = append(h.calls, "tier") }
func (h *replacementHooks) BindScheduledJobs() error         { return h.step("jobs") }
func (h *replacementHooks) PrewarmReplacementSession()       { h.calls = append(h.calls, "prewarm") }
func (h *replacementHooks) PushRosterDelta()                 { h.calls = append(h.calls, "roster") }
func (h *replacementHooks) SessionStarted()                  { h.calls = append(h.calls, "started") }
func (h *replacementHooks) ReplacementFailed()               { h.calls = append(h.calls, "failed") }

func TestSessionNavigationRetainsRuntimeLeaseWhenSwitching(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	t.Setenv(SessionLeasesEnabledEnv, "")
	dir := t.TempDir()
	current := filepath.Join(dir, "current.jsonl")
	lease, err := AcquireRuntimeSessionLease(current, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lease.Release)
	other := NewSessionFile(dir, nil, 0)
	other.Path = filepath.Join(dir, "next.jsonl")
	if err := other.Rewrite(); err != nil {
		t.Fatal(err)
	}
	nav := sessionNavigation{AgentDir: dir, CurrentSessionPath: current, CurrentLease: lease}
	target, err := nav.prepareSwitchSession(other.Path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if target.Lease == nil || target.Lease == lease || target.Lease.SessionPath != CanonicalSessionPath(other.Path) {
		t.Fatalf("switched session has no distinct target lease: %v", target.Lease)
	}
	t.Cleanup(target.Lease.Release)
}

func TestSessionNavigationSharesLeaseForSameSession(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	t.Setenv(SessionLeasesEnabledEnv, "1")
	t.Setenv(SessionLeaseOwnerIDEnv, "navigation-test")
	dir := t.TempDir()
	agent := t.TempDir()
	n := sessionNavigation{SessionDir: dir, AgentDir: agent}
	target, err := n.prepareNewSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	if target.Lease == nil {
		t.Fatal("lease not acquired")
	}
	n.CurrentLease = target.Lease
	n.CurrentSessionPath = target.File.Path
	switched, err := n.prepareSwitchSession(target.File.Path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if switched.Lease != target.Lease {
		t.Fatal("same-session lease was not shared")
	}
	target.Lease.Release()
}

func seedTranscriptRows(t *testing.T, rows ...string) {
	t.Helper()
	store, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	var header struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(rows[0]), &header); err != nil {
		t.Fatal(err)
	}
	if err := store.Create(context.Background(), header.ID, rows[0]); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(context.Background(), header.ID, rows[1:]...); err != nil {
		t.Fatal(err)
	}
}

func TestSessionArtifactDirectoryBeforeTranscriptPersistence(t *testing.T) {
	home := t.TempDir()
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	sessionDir := filepath.Join(home, "session-artifacts", "parent", "child")
	if err := store.RegisterSessionDir(context.Background(), "child-session", sessionDir); err != nil {
		t.Fatal(err)
	}
	got := core.SessionArtifactDirForHome(home, "child-session")
	want := filepath.Join(filepath.Dir(sessionDir), "session-artifacts", "child-session")
	if got == nil || *got != want {
		t.Fatalf("artifact directory = %v, want %s", got, want)
	}
}
