package daemon

import (
	"context"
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
