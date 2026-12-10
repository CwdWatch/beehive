package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/db"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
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
func TestSessionBindingPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	options := SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")}
	supervisor, err := NewSupervisor(options)
	if err != nil {
		t.Fatal(err)
	}
	id, file := "session", filepath.Join(dir, "session.jsonl")
	for _, active := range []string{"first", "second"} {
		if err := supervisor.RecordSessionBinding(active, &id, &file); err != nil {
			t.Fatal(err)
		}
	}
	restarted, err := NewSupervisor(options)
	if err != nil {
		t.Fatal(err)
	}
	got := restarted.sessionBindings.bindingFor("first")
	if got == nil || got.ActiveSessionID != "second" || got.SessionID == nil || *got.SessionID != id {
		t.Fatalf("binding after restart: %#v", got)
	}
}

func TestSessionBindingConcurrentWriters(t *testing.T) {
	dir := t.TempDir()
	options := SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")}
	supervisor, err := NewSupervisor(options)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprint(i)
			file := filepath.Join(dir, id)
			if err := supervisor.RecordSessionBinding(id, &id, &file); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	restarted, err := NewSupervisor(options)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		id := fmt.Sprint(i)
		if restarted.sessionBindings.bindingFor(id) == nil {
			t.Fatalf("missing %s", id)
		}
	}
}

func TestSupervisorBindingsImportIdempotent(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "sock")
	file := filepath.Join(dir, "session")
	source := filepath.Join(dir, "daemon-workers", "abc", SupervisorConfigFileName)
	if err := os.MkdirAll(filepath.Dir(source), 0700); err != nil {
		t.Fatal(err)
	}
	config := PersistedSupervisorConfig{Version: 1, SocketPath: socket, DefaultSessionDir: &dir, Bindings: map[string]sessionBinding{"old": {ActiveSessionID: "new", SessionFile: &file}}}
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	database, err := db.OpenHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := importSupervisorBindings(context.Background(), dir, database); err != nil {
			t.Fatal(err)
		}
	}
	got, err := loadSupervisorBindings(database, socket)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, config.Bindings) {
		t.Fatalf("bindings: %#v", got)
	}
	if _, err := os.Stat(filepath.Join(db.LegacyDir(dir, supervisorBindingsArea), "abc", SupervisorConfigFileName)); err != nil {
		t.Fatal(err)
	}
}

func TestStaleBindingCannotReviveDeletedChild(t *testing.T) {
	dir := t.TempDir()
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	id := "child-session"
	file := id
	header := `{"type":"session","version":3,"id":"child-session","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work","rlmDepth":1}`
	transcripts, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Create(context.Background(), id, header); err != nil {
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
	for _, descriptor := range []WorkerDescriptor{old, current} {
		path := filepath.Join(supervisor.descriptorDir, descriptor.WorkerID+".json")
		if err := PersistWorker(path, descriptor); err != nil {
			t.Fatal(err)
		}
	}
	var counts [5]atomic.Uint64
	kept := supervisor.retireSupersededDescriptors([]WorkerDescriptor{old, current}, &counts)
	if len(kept) != 1 || kept[0].WorkerID != "current" {
		t.Fatalf("kept %#v", kept)
	}
	if _, err := workerdescriptors.Read(filepath.Join(supervisor.descriptorDir, "old.json")); !os.IsNotExist(err) {
		t.Fatalf("superseded descriptor not removed: %v", err)
	}
	if binding := supervisor.sessionBindings.bindingFor("old"); binding == nil || binding.SessionID == nil || *binding.SessionID != sessionID {
		t.Fatalf("old id lost its session: %#v", binding)
	}
}
