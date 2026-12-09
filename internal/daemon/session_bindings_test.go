package daemon

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestSessionBindingSupersede(t *testing.T) {
	table := newSessionBindingTable()
	id, file := "session", "/missing/session.jsonl"
	if _, _, ok := table.record("worker1", &id, &file); ok {
		t.Fatal("first bind superseded")
	}
	ids, b, ok := table.record("worker2", &id, &file)
	if !ok || len(ids) != 1 || ids[0] != "worker1" || b.ActiveSessionID != "worker2" {
		t.Fatalf("supersede = %v, %#v, %v", ids, b, ok)
	}
	if got := table.bindingFor("worker1"); got == nil || got.ActiveSessionID != "worker2" {
		t.Fatalf("old id not redirected: %#v", got)
	}
	table.forgetFile(file)
	if table.bindingFor("worker1") != nil {
		t.Fatal("forgotten binding remains")
	}
}

func TestSessionBindingDoesNotSupersedeDifferentDurableIdentity(t *testing.T) {
	table := newSessionBindingTable()
	file := "/missing/shared.jsonl"
	first := "session-a"
	other := "session-b"
	table.record("worker-a", &first, &file)
	ids, _, ok := table.record("worker-b", &other, &file)
	if ok || len(ids) != 0 {
		t.Fatalf("foreign session superseded binding: %v", ids)
	}
	if got := table.bindingFor("worker-a"); got == nil || got.ActiveSessionID != "worker-a" {
		t.Fatalf("foreign binding rewrote old id: %#v", got)
	}
}
func TestSessionBindingPersistenceFailureReachesCallerAndCanRetry(t *testing.T) {
	dir := t.TempDir()
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	config := supervisor.sessionBindings.configPath
	original, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	id, file := "session", filepath.Join(dir, "session.jsonl")
	if err := supervisor.RecordSessionBinding("active", &id, &file); err == nil {
		t.Fatal("missing config did not fail")
	}
	if err := os.WriteFile(config, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := supervisor.RecordSessionBinding("active", &id, &file); err != nil {
		t.Fatal(err)
	}
	loaded := LoadSupervisorConfig(config, supervisor.options.SocketPath)
	if loaded == nil || loaded.Bindings["active"].SessionID == nil || *loaded.Bindings["active"].SessionID != id {
		t.Fatal("retry did not persist binding")
	}
}

func TestInvalidBindingConfigIsNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	options := SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")}
	supervisor, err := NewSupervisor(options)
	if err != nil {
		t.Fatal(err)
	}
	config := supervisor.sessionBindings.configPath
	if err := os.WriteFile(config, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSupervisor(options); err == nil {
		t.Fatal("invalid config was overwritten")
	}
}

func TestStaleBindingCannotReviveDeletedChild(t *testing.T) {
	dir := t.TempDir()
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	id := "child-session"
	file := filepath.Join(dir, "child.jsonl")
	header := `{"type":"session","version":3,"id":"child-session","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work","rlmDepth":1}` + "\n"
	if err := os.WriteFile(file, []byte(header), 0600); err != nil {
		t.Fatal(err)
	}
	ledger, err := supervisor.rlmSpawnLedgerFor(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.AppendSpawn(RlmSpawnInput{ChildID: "child", Parent: filepath.Join(dir, "parent.jsonl"), Child: file, Depth: 1, Name: "child"}); err != nil {
		t.Fatal(err)
	}
	if err := ledger.AppendDelete("child", file, RlmLedgerDeleteUser); err != nil {
		t.Fatal(err)
	}
	outcome := supervisor.wakeBoundSession(context.Background(), &sessionBinding{SessionID: &id, SessionFile: &file})
	if outcome.Kind != WakeOutcomeFailed || outcome.Message != "saved child session has been deleted" {
		t.Fatalf("outcome: %+v", outcome)
	}
}

func TestSessionBindingRejectsMissingDurableFile(t *testing.T) {
	table := newSessionBindingTable()
	id := "session"
	if _, _, ok := table.record("worker", &id, nil); ok || table.bindingFor("worker") != nil {
		t.Fatal("in-memory session entered durable table")
	}
}

// Several descriptors could exist for one session file; boot adopted whichever came first, so the
// session came back under an old active id after every restart.
func TestBootKeepsNewestDescriptorPerSessionFile(t *testing.T) {
	dir := t.TempDir()
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	file, sessionID := filepath.Join(dir, "session.jsonl"), "session"
	const deadPID = 1 << 30
	old := WorkerDescriptor{WorkerID: "old", PID: deadPID, SessionFile: file, RootSessionID: &sessionID}
	current := WorkerDescriptor{WorkerID: "current", PID: deadPID, SessionFile: file, RootSessionID: &sessionID}
	for i, descriptor := range []WorkerDescriptor{old, current} {
		path := filepath.Join(supervisor.descriptorDir, descriptor.WorkerID+".json")
		if err := PersistWorker(path, descriptor); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(time.Duration(i-2) * time.Minute)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	var counts [5]atomic.Uint64
	kept := supervisor.retireSupersededDescriptors([]WorkerDescriptor{old, current}, &counts)
	if len(kept) != 1 || kept[0].WorkerID != "current" {
		t.Fatalf("kept %#v", kept)
	}
	if _, err := os.Stat(filepath.Join(supervisor.descriptorDir, "old.json")); !os.IsNotExist(err) {
		t.Fatalf("superseded descriptor not removed: %v", err)
	}
	if binding := supervisor.sessionBindings.bindingFor("old"); binding == nil || binding.SessionID == nil || *binding.SessionID != sessionID {
		t.Fatalf("old id lost its session: %#v", binding)
	}
}
