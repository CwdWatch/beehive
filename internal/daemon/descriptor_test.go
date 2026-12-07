package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDescriptorPersistReloadPreservesUnknownFieldsAndCommand(t *testing.T) {
	dir := t.TempDir()
	workerID := "worker-a"
	session := "/sessions/a.jsonl"
	noSession := false
	d := WorkerDescriptor{Version: 2, WorkerID: workerID, PID: 42, SocketPath: "/tmp/worker.sock", RecoveryJournalPath: "/tmp/recovery.jsonl", SupervisorSocketPath: "/tmp/daemon.sock", AuthenticationToken: "token", RootActiveSessionID: "root-a", CreatedAt: "then", UpdatedAt: "then", Lifecycle: "ready", CreateCommand: WorkerCreateCommand{SessionPath: &session, NoSession: &noSession, Rest: map[string]json.RawMessage{"cwd": json.RawMessage(`"/work"`)}}, Rest: map[string]json.RawMessage{"futureField": json.RawMessage(`true`)}}
	path := filepath.Join(dir, workerID+".json")
	if err := PersistWorker(path, d); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadDescriptors(dir, "/tmp/daemon.sock")
	if err != nil || len(loaded) != 1 {
		t.Fatalf("loaded=%#v err=%v", loaded, err)
	}
	got := loaded[0]
	if string(got.Rest["futureField"]) != "true" || got.CreateCommand.SessionPath == nil || *got.CreateCommand.SessionPath != session || got.CreateCommand.NoSession == nil || *got.CreateCommand.NoSession || string(got.CreateCommand.Rest["cwd"]) != `"/work"` {
		t.Fatalf("descriptor=%#v", got)
	}
	if got.OrphanProcessJournalPath == nil || *got.OrphanProcessJournalPath != orphanJournalPath(dir, workerID) {
		t.Fatalf("orphan path=%v", got.OrphanProcessJournalPath)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestLoadDescriptorsRejectsUnknownLifecycle(t *testing.T) {
	dir := t.TempDir()
	descriptor := `{"version":2,"workerId":"w","pid":9,"socketPath":"/w.sock","recoveryJournalPath":"/j","supervisorSocketPath":"/s","authenticationToken":"t","rootActiveSessionId":"a","createdAt":"c","updatedAt":"u","lifecycle":"future","createCommand":{},"consecutiveFailures":0}`
	if err := os.WriteFile(filepath.Join(dir, "worker.json"), []byte(descriptor), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadDescriptors(dir, "/s")
	if err != nil || len(loaded) != 0 {
		t.Fatalf("loaded=%#v err=%v; unknown lifecycle must be rejected", loaded, err)
	}
}

func TestNormalizeDescriptorPathTrimsOnlyTrailingSlashes(t *testing.T) {
	if got := normalizeDescriptorPath("/tmp/../var//"); got != "/tmp/../var" {
		t.Fatalf("normalized path = %q", got)
	}
	if err := ValidateDescriptor(WorkerDescriptor{Version: 2, WorkerID: "w", PID: 1, SocketPath: "w.sock", AuthenticationToken: "token", RootActiveSessionID: "root", SupervisorSocketPath: "/tmp/../var//"}, "/tmp/../var"); err != nil {
		t.Fatalf("equivalent trailing slashes should validate: %v", err)
	}
	if err := ValidateDescriptor(WorkerDescriptor{Version: 2, WorkerID: "w", PID: 1, SocketPath: "w.sock", AuthenticationToken: "token", RootActiveSessionID: "root", SupervisorSocketPath: "/tmp/../var"}, "/var"); err == nil {
		t.Fatal("path components must not be cleaned")
	}
}

func TestReadIdentityPendingAllowsEmptyValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "worker.json")
	if err := os.WriteFile(identityPendingPath(path), []byte(`{"sessionId":"","sessionFile":"","movedAt":""}`), 0600); err != nil {
		t.Fatal(err)
	}
	id, file, movedAt, ok := ReadIdentityPending(path)
	if !ok || id != "" || file != "" || movedAt != "" {
		t.Fatalf("pending = (%q, %q, %q, %v)", id, file, movedAt, ok)
	}
}

func TestDescriptorConfigAndAtomicWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "supervisor-config")
	socket := filepath.Join(dir, "daemon.sock")
	sessionDir := filepath.Join(dir, "sessions")
	if err := PersistSupervisorConfig(path, PersistedSupervisorConfig{Version: 1, SocketPath: socket, DefaultSessionDir: &sessionDir}); err != nil {
		t.Fatal(err)
	}
	got := LoadSupervisorConfig(path, socket)
	if got == nil || got.DefaultSessionDir == nil || *got.DefaultSessionDir != sessionDir {
		t.Fatalf("config=%#v", got)
	}
	if err := WriteFileAtomic(filepath.Join(dir, "replace.json"), []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomicUnsynced(filepath.Join(dir, "replace.json"), []byte("two")); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "replace.json"))
	if err != nil || string(b) != "two" {
		t.Fatalf("content=%q err=%v", b, err)
	}
}
