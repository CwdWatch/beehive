package daemon

import (
	"context"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"testing"
)

type fakeRootIdentity struct {
	id, file, updated string
	commandPath       string
	noSession         bool
	pending           *PendingIdentity
	fail              int
	marked            bool
	binding           string
	logs              []string
}

func (f *fakeRootIdentity) IdentityDescriptor() (string, string, string) {
	return f.id, f.file, f.updated
}
func (f *fakeRootIdentity) SetRootIdentity(id, file string) {
	f.id, f.file, f.commandPath, f.noSession = id, file, file, false
}
func (f *fakeRootIdentity) PersistRootIdentity() error {
	if f.fail > 0 {
		f.fail--
		return errIdentityWrite
	}
	return nil
}
func (f *fakeRootIdentity) ReadIdentityPending() *PendingIdentity { return f.pending }
func (f *fakeRootIdentity) ClearIdentityPending() error           { f.pending = nil; return nil }
func (f *fakeRootIdentity) WriteIdentityPending(id, file, at string) error {
	f.pending = &PendingIdentity{id, file, at}
	return nil
}
func (f *fakeRootIdentity) MarkIdentityPersistPending(v bool)     { f.marked = v }
func (f *fakeRootIdentity) RecordIdentityBinding(id, file string) { f.binding = id + "|" + file }
func (f *fakeRootIdentity) IdentityPersistPending() bool          { return f.marked }
func (f *fakeRootIdentity) NoteIdentityPersistFailed()            {}
func (f *fakeRootIdentity) LogIdentity(v string)                  { f.logs = append(f.logs, v) }

type identityWriteError struct{}

func (identityWriteError) Error() string { return "write failed" }

var errIdentityWrite error = identityWriteError{}

func TestFollowRootIdentityRetriesAndWritesPendingAfterDoubleFailure(t *testing.T) {
	f := &fakeRootIdentity{id: "old", file: "old.jsonl", fail: 2}
	if !FollowRootIdentity(f, "new", "new.jsonl", "now") {
		t.Fatal("root row should be accepted")
	}
	if f.id != "new" || f.file != "new.jsonl" || !f.marked || f.pending == nil {
		t.Fatalf("move not held: %+v", f)
	}
	if f.commandPath != "new.jsonl" || f.noSession {
		t.Fatalf("replay create command not followed: %+v", f)
	}
	if f.pending.SessionID != "new" || f.binding != "new|new.jsonl" {
		t.Fatalf("identity not durably routed: %+v", f)
	}
}
func TestApplyIdentityPendingFreshnessAndEquality(t *testing.T) {
	for _, tc := range []struct {
		updated, moved string
		want           string
	}{{"1", "2", "new"}, {"2", "2", "old"}, {"3", "2", "old"}} {
		f := &fakeRootIdentity{id: "old", file: "old.jsonl", updated: tc.updated, pending: &PendingIdentity{SessionID: "new", SessionFile: "new.jsonl", MovedAt: tc.moved}}
		ApplyIdentityPending(f)
		if f.id != tc.want {
			t.Fatalf("updated=%s moved=%s got %s", tc.updated, tc.moved, f.id)
		}
	}
}
func TestFollowRootRosterSummaryDistinguishesRootAndChild(t *testing.T) {
	f := &fakeRootIdentity{}
	if FollowRootRosterSummary(f, false, map[string]any{"sessionId": "s"}, "t") {
		t.Fatal("missing root row must not reconcile")
	}
	if !FollowRootRosterSummary(f, true, map[string]any{"activeSessionId": "w"}, "t") {
		t.Fatal("identity-free root row is an accepted live word")
	}
}

type rootRosterTest struct {
	id  string
	row map[string]any
}

func (r rootRosterTest) RootRosterSummary(id string) (map[string]any, bool) {
	return r.row, id == r.id && r.row != nil
}
func TestSyncRootIdentityRequiresOwnRosterAddress(t *testing.T) {
	f := &fakeRootIdentity{id: "old", file: "old.jsonl"}
	row := map[string]any{"sessionId": "new", "sessionFile": "new.jsonl"}
	if SyncRootIdentityFromRoster(f, rootRosterTest{id: "child", row: row}, "root", "t") {
		t.Fatal("child row must not resolve root address")
	}
	if !SyncRootIdentityFromRoster(f, rootRosterTest{id: "root", row: row}, "root", "t") {
		t.Fatal("root row should follow")
	}
	if f.id != "new" {
		t.Fatalf("identity did not move: %s", f.id)
	}
}

func TestSupervisorRootRosterSummaryResolvesByActiveSession(t *testing.T) {
	supervisor := &Supervisor{roster: NewAgentRoster()}
	workerID := "worker-root"
	supervisor.rosterMu.Lock()
	supervisor.roster.WriteSummary(json.RawMessage(`{"activeSessionId":"root-active","sessionId":"root-session","sessionFile":"/sessions/root.jsonl"}`), &workerID, nil)
	supervisor.rosterMu.Unlock()

	var lookup RootRosterLookup = supervisor
	summary, found := lookup.RootRosterSummary("root-active")
	if !found || summary["sessionId"] != "root-session" || summary["sessionFile"] != "/sessions/root.jsonl" {
		t.Fatalf("root roster summary = %#v, found=%v", summary, found)
	}
	if _, found = lookup.RootRosterSummary("child-active"); found {
		t.Fatal("child address resolved as the root row")
	}
}

func TestRootIdentityRetryBackoffCapsAtFiveSeconds(t *testing.T) {
	for _, tc := range []struct {
		attempt uint32
		ms      uint64
	}{{0, 250}, {1, 500}, {4, 4000}, {5, 5000}, {100, 5000}} {
		if got := ReconciliationDelay(tc.attempt); got != tc.ms {
			t.Errorf("attempt %d delay %d want %d", tc.attempt, got, tc.ms)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	RetryIdentityReconciliationUntil(ctx, func() bool { called = true; return false }, func() bool { called = true; return true }, func() bool { called = true; return true }, func() bool { called = true; return false })
	if called {
		t.Fatal("cancelled retry evaluated supervisor state")
	}
}

func TestSupervisorIdentityStateKeepsLiveIdentityOnPersistFailure(t *testing.T) {
	path := testDescriptorPath(t)
	if err := workerdescriptors.Write(path, []byte(`invalid`)); err != nil {
		t.Fatal(err)
	}
	oldID, oldPath, noSession := "old", "old.jsonl", true
	resident := NewResidentWorker("w", WorkerDescriptor{
		RootSessionID: &oldID, SessionFile: oldPath,
		CreateCommand: WorkerCreateCommand{SessionPath: &oldPath, NoSession: &noSession},
	}, path)
	state := &supervisorResidentIdentityState{resident: resident}
	state.SetRootIdentity("new", "new.jsonl")
	if err := state.PersistRootIdentity(); err == nil {
		t.Fatal("expected descriptor persistence to fail")
	}
	descriptor := resident.Descriptor
	if descriptor.RootSessionID == nil || *descriptor.RootSessionID != "new" ||
		descriptor.SessionFile != "new.jsonl" || descriptor.CreateCommand.SessionPath == nil ||
		*descriptor.CreateCommand.SessionPath != "new.jsonl" || descriptor.CreateCommand.NoSession != nil {
		t.Fatalf("live descriptor did not follow identity: %+v", descriptor)
	}
}

func TestSupervisorIdentityStatePersistsOrderedDescriptorAndSideRecord(t *testing.T) {
	path := testDescriptorPath(t)
	original := `{"version":2,"workerId":"w","unknown":{"keep":true},"updatedAt":"1","rootSessionId":"old","sessionFile":"old.jsonl","createCommand":{"noSession":true,"cwd":"/work"}}`
	if err := workerdescriptors.Write(path, []byte(original)); err != nil {
		t.Fatal(err)
	}
	supervisor := &Supervisor{sessionBindings: newSessionBindingTable()}
	resident := NewResidentWorker("w", WorkerDescriptor{SessionFile: "old.jsonl"}, path)
	state := &supervisorResidentIdentityState{supervisor: supervisor, resident: resident}
	state.SetRootIdentity("new", "new.jsonl")
	if err := state.PersistRootIdentity(); err != nil {
		t.Fatal(err)
	}
	data, err := workerdescriptors.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]json.RawMessage
	if err = json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	var id, file string
	_ = json.Unmarshal(saved["rootSessionId"], &id)
	_ = json.Unmarshal(saved["sessionFile"], &file)
	if id != "new" || file != "new.jsonl" || resident.Descriptor.SessionFile != "new.jsonl" {
		t.Fatalf("identity not followed: %s", data)
	}
	var command map[string]json.RawMessage
	_ = json.Unmarshal(saved["createCommand"], &command)
	var sessionPath string
	_ = json.Unmarshal(command["sessionPath"], &sessionPath)
	if sessionPath != "new.jsonl" || string(command["noSession"]) != "null" || string(saved["unknown"]) != `{"keep":true}` {
		t.Fatalf("replay/unknown fields: %s", data)
	}
	state.RecordIdentityBinding("new", "new.jsonl")
	binding := supervisor.sessionBindings.bindingFor("w")
	if binding == nil || binding.SessionID == nil || *binding.SessionID != "new" {
		t.Fatalf("binding not recorded: %#v", binding)
	}
	if err := state.WriteIdentityPending("next", "next.jsonl", "2"); err != nil {
		t.Fatal(err)
	}
	pending := state.ReadIdentityPending()
	if pending == nil || pending.SessionID != "next" || pending.SessionFile != "next.jsonl" || pending.MovedAt != "2" {
		t.Fatalf("pending record: %#v", pending)
	}
	if err := state.ClearIdentityPending(); err != nil {
		t.Fatal(err)
	}
	if state.ReadIdentityPending() != nil {
		t.Fatal("pending record remained after clear")
	}
}
