package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
)

func testDescriptorDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "daemon-workers", "socket")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func testDescriptorPath(t *testing.T) string {
	return filepath.Join(testDescriptorDir(t), "worker.json")
}

func TestDescriptorPersistReloadPreservesUnknownFieldsAndCommand(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "daemon-workers", "socket")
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
	if _, err := workerdescriptors.Read(path); err != nil {
		t.Fatal(err)
	}
}

func TestDescriptorBootReloadFromRustFixture(t *testing.T) {
	fixture, err := os.ReadFile("testdata/worker-descriptor-cwd.json")
	if err != nil {
		t.Fatal(err)
	}
	dir := testDescriptorDir(t)
	path := filepath.Join(dir, "X.json")
	if err := workerdescriptors.Write(path, fixture); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadDescriptors(dir, "X")
	if err == nil || len(loaded) != 0 {
		t.Fatalf("zero-pid fixture must not pass boot validation: loaded=%#v err=%v", loaded, err)
	}
	// The Rust serialization fixture uses PID zero; boot validation requires a nonzero PID.
	fixture = bytes.Replace(fixture, []byte(`"pid": 0`), []byte(`"pid": 42`), 1)
	if err := workerdescriptors.Write(path, fixture); err != nil {
		t.Fatal(err)
	}
	loaded, err = LoadDescriptors(dir, "X")
	if err != nil || len(loaded) != 1 {
		t.Fatalf("boot load: loaded=%#v err=%v", loaded, err)
	}
	if err := PersistWorker(path, loaded[0]); err != nil {
		t.Fatal(err)
	}
	loaded, err = LoadDescriptors(dir, "X")
	if err != nil || len(loaded) != 1 {
		t.Fatalf("boot reload: loaded=%#v err=%v", loaded, err)
	}
	d := loaded[0]
	if d.CreateCommand.SessionPath == nil || *d.CreateCommand.SessionPath != "X" || string(d.CreateCommand.Rest["cwd"]) != `"X"` || string(d.CreateCommand.Rest["type"]) != `"create"` {
		t.Fatalf("boot reload lost create command: %#v", d.CreateCommand)
	}
	if got := WorkerLaunchEnv(dir, "X", "instance", d)[WorkerCwdEnv]; got != "X" {
		t.Fatalf("reloaded launch cwd = %q, want X", got)
	}
}

func TestDescriptorCreateCommandUsesDurableFieldOrder(t *testing.T) {
	dir := testDescriptorDir(t)
	session := "/sessions/a.jsonl"
	noSession := false
	d := WorkerDescriptor{Version: 2, WorkerID: "worker", PID: 42, SocketPath: "/worker.sock", SupervisorSocketPath: "/daemon.sock", AuthenticationToken: "token", RootActiveSessionID: "root", Lifecycle: "ready", CreateCommand: WorkerCreateCommand{SessionPath: &session, NoSession: &noSession, Rest: map[string]json.RawMessage{"cwd": json.RawMessage(`"/work"`)}}}
	path := filepath.Join(dir, "worker.json")
	if err := PersistWorker(path, d); err != nil {
		t.Fatal(err)
	}
	data, err := workerdescriptors.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	var descriptor struct {
		CreateCommand json.RawMessage `json:"createCommand"`
	}
	if err := json.Unmarshal(data, &descriptor); err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, descriptor.CreateCommand); err != nil {
		t.Fatal(err)
	}
	if got, want := compact.String(), `{"sessionPath":"/sessions/a.jsonl","noSession":false,"cwd":"/work"}`; got != want {
		t.Fatalf("create command = %s, want %s", got, want)
	}
	loaded, err := LoadDescriptors(dir, "/daemon.sock")
	if err != nil || len(loaded) != 1 || loaded[0].CreateCommand.SessionPath == nil || *loaded[0].CreateCommand.SessionPath != session {
		t.Fatalf("loaded=%#v err=%v", loaded, err)
	}
}

func TestDescriptorReloadPreservesCreateCommandExtensionOrder(t *testing.T) {
	dir := testDescriptorDir(t)
	path := filepath.Join(dir, "worker.json")
	descriptor := `{"version":2,"workerId":"w","pid":9,"socketPath":"/w.sock","recoveryJournalPath":"/j","supervisorSocketPath":"/s","authenticationToken":"t","rootActiveSessionId":"a","createdAt":"c","updatedAt":"u","lifecycle":"ready","createCommand":{"z":1,"sessionPath":"/p","a":{"nested":true},"noSession":false,"m":3},"consecutiveFailures":0}`
	if err := workerdescriptors.Write(path, []byte(descriptor)); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadDescriptors(dir, "/s")
	if err != nil || len(loaded) != 1 {
		t.Fatalf("loaded=%#v err=%v", loaded, err)
	}
	if err := PersistWorker(path, loaded[0]); err != nil {
		t.Fatal(err)
	}
	data, err := workerdescriptors.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		CreateCommand json.RawMessage `json:"createCommand"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, got.CreateCommand); err != nil {
		t.Fatal(err)
	}
	if want := `{"sessionPath":"/p","noSession":false,"z":1,"a":{"nested":true},"m":3}`; compact.String() != want {
		t.Fatalf("create command = %s, want %s", compact.String(), want)
	}
}

func TestDescriptorOpaqueValuesMatchSerdeOnReopen(t *testing.T) {
	dir := testDescriptorDir(t)
	path := filepath.Join(dir, "worker.json")
	input := `{"version":2,"workerId":"w","pid":9,"socketPath":"/w","recoveryJournalPath":"/j","supervisorSocketPath":"/s","authenticationToken":"t","rootActiveSessionId":"a","createdAt":"c","updatedAt":"u","lifecycle":"ready","createCommand":{"extra":{"number":1e2,"text":"\u0061<&"}},"consecutiveFailures":0,"future":{"number":-0,"text":"\u0062<&"}}`
	if err := workerdescriptors.Write(path, []byte(input)); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadDescriptors(dir, "/s")
	if err != nil || len(loaded) != 1 {
		t.Fatalf("loaded=%#v err=%v", loaded, err)
	}
	if err := PersistWorker(path, loaded[0]); err != nil {
		t.Fatal(err)
	}
	data, err := workerdescriptors.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"number": 100.0`, `"number": -0.0`, `"text": "a<&"`, `"text": "b<&"`} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("missing %s in %s", want, data)
		}
	}
}

func TestDescriptorReopenRewritePreservesOpaqueFieldOrder(t *testing.T) {
	dir := testDescriptorDir(t)
	path := filepath.Join(dir, "worker.json")
	input := `{"version":2,"workerId":"w","pid":9,"socketPath":"/w.sock","recoveryJournalPath":"/j","orphanProcessJournalPath":"/o","supervisorSocketPath":"/s","authenticationToken":"t","rootActiveSessionId":"a","createdAt":"c","updatedAt":"u","lifecycle":"ready","createCommand":{"z":1,"sessionPath":"/p","a":{"nested":true},"noSession":false},"consecutiveFailures":0,"zFuture":1,"aFuture":{"z":1,"a":2}}`
	if err := workerdescriptors.Write(path, []byte(input)); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadDescriptors(dir, "/s")
	if err != nil || len(loaded) != 1 {
		t.Fatalf("loaded=%#v err=%v", loaded, err)
	}
	if err := PersistWorker(path, loaded[0]); err != nil {
		t.Fatal(err)
	}
	data, err := workerdescriptors.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	var object types.OrderedObject
	if err := json.Unmarshal(data, &object); err != nil {
		t.Fatal(err)
	}
	object.Set("updatedAt", json.RawMessage(`"u"`))
	got, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"version":2,"workerId":"w","pid":9,"socketPath":"/w.sock","recoveryJournalPath":"/j","orphanProcessJournalPath":"/o","supervisorSocketPath":"/s","authenticationToken":"t","rootActiveSessionId":"a","createdAt":"c","updatedAt":"u","lifecycle":"ready","createCommand":{"sessionPath":"/p","noSession":false,"z":1,"a":{"nested":true}},"consecutiveFailures":0,"zFuture":1,"aFuture":{"z":1,"a":2}}`
	if string(got) != want {
		t.Fatalf("rewrite = %s\nwant    = %s", got, want)
	}
}

func TestDescriptorBootRejectsInvalidDurableFields(t *testing.T) {
	base := `{"version":2,"workerId":"w","pid":9,"socketPath":"/w","recoveryJournalPath":"/j","supervisorSocketPath":"/s","authenticationToken":"t","rootActiveSessionId":"a","createdAt":"c","updatedAt":"u","lifecycle":"ready","createCommand":{"sessionPath":"/p"},"consecutiveFailures":0}`
	for _, tc := range []struct{ old, replacement string }{
		{`"createdAt":"c",`, ``},
		{`"consecutiveFailures":0`, `"consecutiveFailures":null`},
		{`"createCommand":{"sessionPath":"/p"}`, `"createCommand":null`},
		{`"sessionPath":"/p"`, `"sessionPath":42`},
	} {
		t.Run(tc.old, func(t *testing.T) {
			dir := testDescriptorDir(t)
			input := strings.Replace(base, tc.old, tc.replacement, 1)
			if err := workerdescriptors.Write(filepath.Join(dir, "w.json"), []byte(input)); err != nil {
				t.Fatal(err)
			}
			loaded, err := LoadDescriptors(dir, "/s")
			if err == nil || len(loaded) != 0 {
				t.Fatalf("loaded=%#v err=%v", loaded, err)
			}
		})
	}
}

func TestLoadDescriptorsRejectsUnknownLifecycle(t *testing.T) {
	dir := testDescriptorDir(t)
	descriptor := `{"version":2,"workerId":"w","pid":9,"socketPath":"/w.sock","recoveryJournalPath":"/j","supervisorSocketPath":"/s","authenticationToken":"t","rootActiveSessionId":"a","createdAt":"c","updatedAt":"u","lifecycle":"future","createCommand":{},"consecutiveFailures":0}`
	if err := workerdescriptors.Write(filepath.Join(dir, "worker.json"), []byte(descriptor)); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadDescriptors(dir, "/s")
	if err == nil || len(loaded) != 0 {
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
	dir := testDescriptorDir(t)
	path := filepath.Join(dir, "worker.json")
	if err := workerdescriptors.WritePending(path, []byte(`{"sessionId":"","sessionFile":"","movedAt":""}`)); err != nil {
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

func TestDescriptorAcceptsCaseDistinctExtensionFields(t *testing.T) {
	input := `{"version":2,"workerId":"w","pid":9,"socketPath":"/w","recoveryJournalPath":"/j","supervisorSocketPath":"/s","authenticationToken":"t","rootActiveSessionId":"a","createdAt":"c","updatedAt":"u","lifecycle":"ready","createCommand":{"SessionPath":{"nested":123}},"consecutiveFailures":0,"Version":{"nested":456}}`
	d, err := decodeWorkerDescriptor([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(workerProcessDescriptor(d))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte(`"SessionPath":{"nested":123}`)) || !bytes.Contains(got, []byte(`"Version":{"nested":456}`)) {
		t.Fatalf("lost extensions: %s", got)
	}
}

func TestDescriptorRejectsDuplicateKnownFieldsButPreservesOpaqueDuplicates(t *testing.T) {
	base := `{"version":2,"workerId":"w","pid":9,"socketPath":"/w","recoveryJournalPath":"/j","supervisorSocketPath":"/s","authenticationToken":"t","rootActiveSessionId":"a","createdAt":"c","updatedAt":"u","lifecycle":"ready","createCommand":{},"consecutiveFailures":0}`
	for _, extra := range []string{`"version":2`, `"workerId":"w"`, `"sessionFile":null,"sessionFile":"/p"`, `"worker\u0049d":"w"`} {
		t.Run(extra, func(t *testing.T) {
			input := strings.TrimSuffix(base, "}") + "," + extra + "}"
			if _, err := decodeWorkerDescriptor([]byte(input)); err == nil {
				t.Fatalf("accepted duplicate known field: %s", input)
			}
		})
	}
	input := strings.TrimSuffix(base, "}") + `,"future":1,"Version":3,"future":2}`
	d, err := decodeWorkerDescriptor([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	if string(d.Rest["future"]) != "2" || string(d.Rest["Version"]) != "3" || strings.Join(d.RestKeys, ",") != "future,Version" {
		t.Fatalf("opaque fields: %#v, order: %#v", d.Rest, d.RestKeys)
	}
}
