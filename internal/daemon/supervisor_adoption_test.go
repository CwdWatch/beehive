package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"net"
	"os"

	"github.com/csmoke66/beehive/internal/db"
	"github.com/csmoke66/beehive/internal/types"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegisteredWorkerPreservesOpaqueFieldsAfterLifecycleMutation(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "s")
	workerSocket := filepath.Join(dir, "w")
	listener, err := net.Listen("unix", workerSocket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		hello, err := types.EncodePrivateFrame([]byte(`{"kind":"outbound","outboundType":"daemon_hello"}`), []byte(`{"type":"daemon_hello"}`), types.DefaultPrivateFrameLimits)
		if err == nil {
			_, err = conn.Write(hello)
		}
		if err != nil {
			done <- err
			return
		}
		reader := types.NewPrivateFrameReader(conn, types.DefaultPrivateFrameLimits)
		for {
			frame, ok, err := reader.ReadFrame()
			if err != nil || !ok {
				done <- err
				return
			}
			var request struct {
				RequestID   string `json:"requestId"`
				CommandType string `json:"commandType"`
			}
			if err = json.Unmarshal(frame.Header, &request); err != nil {
				done <- err
				return
			}
			header, _ := json.Marshal(map[string]any{"kind": "outbound", "outboundType": "response", "requestId": request.RequestID, "ok": true})
			payload, _ := json.Marshal(map[string]any{"id": request.RequestID, "command": request.CommandType, "success": true, "data": map[string]any{}})
			reply, err := types.EncodePrivateFrame(header, payload, types.DefaultPrivateFrameLimits)
			if err == nil {
				_, err = conn.Write(reply)
			}
			if err != nil {
				done <- err
				return
			}
		}
	}()
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: socket})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(supervisor.descriptorDir, "worker.json")
	descriptor := WorkerDescriptor{Version: 2, WorkerID: "worker", PID: uint64(os.Getpid()), SocketPath: workerSocket, SupervisorSocketPath: socket, AuthenticationToken: "token", RootActiveSessionID: "worker", Lifecycle: "ready", Rest: map[string]json.RawMessage{"futureField": json.RawMessage(`{"nested":[1,true]}`)}, CreateCommand: WorkerCreateCommand{Rest: map[string]json.RawMessage{"futureOption": json.RawMessage(`42`)}}}
	if err := PersistWorker(path, descriptor); err != nil {
		t.Fatal(err)
	}
	response := supervisor.HandleWorkerRegister(t.Context(), "1", "response", WorkerRegistration{ActiveSessionID: "worker", SocketPath: workerSocket, PID: os.Getpid()}, "token")
	if !response.Success {
		t.Fatalf("registration failed: %v", response.Error)
	}
	resident := supervisor.registry.Get("worker")
	if resident == nil {
		t.Fatal("no resident")
	}
	defer supervisor.NoteWorkerConnectionLost(context.Background(), resident, resident.connectionEpoch)
	if err := resident.UpdateDescriptor(func(d *WorkerDescriptor) error { d.Lifecycle = "recovering"; return nil }, PersistWorker); err != nil {
		t.Fatal(err)
	}
	raw, err := workerdescriptors.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Lifecycle string                     `json:"lifecycle"`
		Future    json.RawMessage            `json:"futureField"`
		Create    map[string]json.RawMessage `json:"createCommand"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	var future struct {
		Nested []any `json:"nested"`
	}
	if got.Lifecycle != "recovering" || json.Unmarshal(got.Future, &future) != nil || len(future.Nested) != 2 || future.Nested[0] != float64(1) || future.Nested[1] != true || string(got.Create["futureOption"]) != `42` {
		t.Fatal(fmt.Sprintf("descriptor lost fields: %s", raw))
	}
}

func TestWorkerProcessGoneDetectsDeadLedgerDeleteTarget(t *testing.T) {
	if !WorkerProcessGone(context.Background(), 4_000_000_000, nil) {
		t.Fatal("confirmed dead worker was not recognized for ledger-delete completion")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if WorkerProcessGone(ctx, 4_000_000_000, nil) {
		t.Fatal("cancelled liveness check treated the worker as dead")
	}
}

func TestWorkerProcessIdentityGoneRequiresPositiveEvidence(t *testing.T) {
	alive := true
	dead := false
	oldStart := "start-1"
	newStart := "start-2"
	tests := []struct {
		name            string
		processAlive    *bool
		expectedStartID *string
		currentStartID  *string
		want            bool
	}{
		{name: "unknown liveness and identity", want: false},
		{name: "known dead", processAlive: &dead, want: true},
		{name: "matching identity", processAlive: &alive, expectedStartID: &oldStart, currentStartID: &oldStart, want: false},
		{name: "reused pid", processAlive: &alive, expectedStartID: &oldStart, currentStartID: &newStart, want: true},
		{name: "unknown current identity", processAlive: &alive, expectedStartID: &oldStart, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := WorkerProcessIdentityGone(42, test.processAlive, test.expectedStartID, test.currentStartID)
			if got != test.want {
				t.Fatalf("WorkerProcessIdentityGone() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestRegisteredAdoptionPreservesOpaqueFieldsDuringIdentityRepair(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "daemon.sock")
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: socket})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(supervisor.descriptorDir, "worker.json")
	descriptor := WorkerDescriptor{
		Version: 2, WorkerID: "worker", PID: uint64(os.Getpid()),
		SocketPath: filepath.Join(dir, "missing.sock"), SupervisorSocketPath: socket,
		AuthenticationToken: "token", RootActiveSessionID: "worker", Lifecycle: "ready",
		Rest: map[string]json.RawMessage{"futureField": json.RawMessage(`{"nested":[1,true]}`)},
	}
	if err := PersistWorker(path, descriptor); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(dir, "moved.jsonl")
	if err := WriteIdentityPending(path, "moved", moved, "9999-12-04T00:00:01.000Z"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = supervisor.adoptRegisteredWorker(ctx, WorkerRegistration{ActiveSessionID: "worker", PID: os.Getpid()}, "token")
	raw, err := workerdescriptors.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	var persisted map[string]json.RawMessage
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	var future struct {
		Nested []any `json:"nested"`
	}
	if string(persisted["sessionFile"]) != `"`+moved+`"` || json.Unmarshal(persisted["futureField"], &future) != nil || len(future.Nested) != 2 || future.Nested[0] != float64(1) || future.Nested[1] != true {
		t.Fatalf("identity repair lost descriptor data: %s", raw)
	}
}

func TestLoadedWorkerPreservesOpaqueFieldsDuringLifecycleMutation(t *testing.T) {
	dir := testDescriptorDir(t)
	socket := filepath.Join(dir, "daemon.sock")
	path := filepath.Join(dir, "worker.json")
	descriptor := WorkerDescriptor{
		Version: 2, WorkerID: "worker", PID: uint64(os.Getpid()), SocketPath: filepath.Join(dir, "worker.sock"),
		SupervisorSocketPath: socket, AuthenticationToken: "token", RootActiveSessionID: "worker", Lifecycle: "ready",
		Rest: map[string]json.RawMessage{"futureField": json.RawMessage(`{"nested":[1,true]}`)},
	}
	if err := PersistWorker(path, descriptor); err != nil {
		t.Fatal(err)
	}
	descriptors, err := LoadDescriptors(dir, socket)
	if err != nil || len(descriptors) != 1 {
		t.Fatalf("load descriptors: %v, %v", descriptors, err)
	}
	resident := NewResidentWorker("worker", descriptors[0], path)
	if err := resident.UpdateDescriptor(func(d *WorkerDescriptor) error { d.Lifecycle = "recovering"; return nil }, PersistWorker); err != nil {
		t.Fatal(err)
	}
	raw, err := workerdescriptors.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	var got WorkerProcessDescriptor
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	var future struct {
		Nested []any `json:"nested"`
	}
	if got.Lifecycle != "recovering" || json.Unmarshal(got.Rest.Values["futureField"], &future) != nil || len(future.Nested) != 2 || future.Nested[0] != float64(1) || future.Nested[1] != true {
		t.Fatalf("lifecycle update lost descriptor data: %s", raw)
	}
}

func TestAdoptionChecksArchiveStateOfRepairedIdentity(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	socket := filepath.Join(dir, "daemon.sock")
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: socket})
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(dir, "moved.jsonl")
	seedTranscriptRows(t,
		`{"type":"session","version":3,"id":"moved","timestamp":"2026-12-04T00:00:00Z","cwd":"/"}`,
		`{"type":"session_state","id":"mode","parentId":null,"timestamp":"2026-12-04T00:00:00Z","state":{"status":"archived"}}`,
	)
	journalPath := filepath.Join(dir, "recovery.jsonl")
	journal, err := OpenWorkerRecoveryJournal(dir, journalPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	if err := journal.Record("active", "moved", &moved, true, "prompt"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(supervisor.descriptorDir, "worker.json")
	descriptor := WorkerDescriptor{
		WorkerID: "worker", PID: uint64(os.Getpid()), ProcessStartID: new("not-the-current-process"), SocketPath: filepath.Join(dir, "missing.sock"),
		SessionFile: filepath.Join(dir, "old.jsonl"), RecoveryJournalPath: journalPath,
		UpdatedAt: "2026-12-04T00:00:00.000Z",
	}
	encoded, err := json.Marshal(workerProcessDescriptor(descriptor))
	if err != nil {
		t.Fatal(err)
	}
	if err := workerdescriptors.Write(path, encoded); err != nil {
		t.Fatal(err)
	}
	if err := WriteIdentityPending(path, "moved", moved, "2026-12-04T00:00:01.000Z"); err != nil {
		t.Fatal(err)
	}
	// Fence off actual spawning even if a regression bypasses the archive veto.
	supervisor.shuttingDown.Store(true)
	got := supervisor.adoptPersistedWorker(t.Context(), path, descriptor)
	log, err := os.ReadFile(supervisor.log.Path)
	if got != AdoptionSkippedIdle || err != nil || !strings.Contains(string(log), (RevivalVeto{Kind: RevivalSessionArchived}).LogReason()) {
		t.Fatalf("adoption = %v, want archived destination veto: %s (%v)", got, log, err)
	}
}

func TestAdoptionRestoresIdleAncestorsOfRevivedSubagent(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	socket := filepath.Join(dir, "s")
	s, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: socket})
	if err != nil {
		t.Fatal(err)
	}
	defer s.beginShutdown()
	for id, parent := range map[string]string{"root": "", "parent": "root", "child": "parent", "idle": "other", "other": ""} {
		d := WorkerDescriptor{
			Version: 2, WorkerID: id, RootActiveSessionID: id, PID: 4_000_000_000, Lifecycle: "ready",
			SocketPath: filepath.Join(dir, id+".sock"), SupervisorSocketPath: socket, AuthenticationToken: "token",
			RecoveryJournalPath: filepath.Join(dir, id+".recovery.jsonl"), CreateCommand: WorkerCreateCommand{NoSession: new(true)},
		}
		if parent != "" {
			d.CreateCommand.Rest = map[string]json.RawMessage{
				"runtimeMetadata": json.RawMessage(fmt.Sprintf(`{"kind":"subagent","rlmChildId":%q,"parentActiveSessionId":%q}`, id, parent)),
			}
		}
		if id == "child" {
			journal, err := OpenWorkerRecoveryJournal(dir, d.RecoveryJournalPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := journal.Record(id, id, nil, true, "prompt"); err != nil {
				t.Fatal(err)
			}
			if err := journal.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if err := PersistWorker(filepath.Join(s.descriptorDir, id+".json"), d); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AdoptPersistedWorkers(t.Context()); err != nil {
		log, _ := os.ReadFile(s.log.Path)
		t.Fatalf("%v: %s", err, log)
	}
	for _, id := range []string{"child", "parent", "root"} {
		if s.registry.Get(id) == nil {
			t.Fatalf("missing %s after boot", id)
		}
	}
	if len(s.registry.List()) != 3 {
		t.Fatal("unrelated idle family revived")
	}
}

func TestAdoptionReportsUnreadableRecoveryJournal(t *testing.T) {
	dir := t.TempDir()
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	descriptor := WorkerDescriptor{
		WorkerID: "worker", PID: uint64(os.Getpid()), ProcessStartID: new("not-the-current-process"), SocketPath: filepath.Join(dir, "missing.sock"),
		RecoveryJournalPath: dir,
	}
	d, key, err := openJournalDB(dir, descriptor.RecoveryJournalPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.Exec("INSERT INTO journals_recovery VALUES(?,?,?)", key, "active", "not json"); err != nil {
		t.Fatal(err)
	}
	if got := supervisor.adoptPersistedWorker(t.Context(), filepath.Join(dir, "worker.json"), descriptor); got != AdoptionFailed {
		t.Fatalf("adoption = %v, want failure for an unreadable recovery journal", got)
	}
	if supervisor.registry.Get(descriptor.WorkerID) != nil {
		t.Fatal("worker with unreadable recovery journal was registered")
	}
}

func TestAdoptionReadsBusyJournalWhileWriterLockIsHeld(t *testing.T) {
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "worker.recovery.jsonl")
	journal, err := OpenWorkerRecoveryJournal(dir, journalPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	if err := journal.Record("active", "session", nil, true, "prompt"); err != nil {
		t.Fatal(err)
	}
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	descriptor := WorkerDescriptor{
		WorkerID: "worker", PID: uint64(os.Getpid()), ProcessStartID: new("not-the-current-process"), SocketPath: filepath.Join(dir, "missing.sock"),
		Lifecycle: "failed", RecoveryJournalPath: journalPath,
	}
	if got := supervisor.adoptPersistedWorker(t.Context(), filepath.Join(dir, "worker.json"), descriptor); got != AdoptionSkippedIdle {
		t.Fatalf("adoption = %v, want a normal revival veto for the failed lifecycle", got)
	}
	log, err := os.ReadFile(supervisor.log.Path)
	if err != nil || !strings.Contains(string(log), (RevivalVeto{Kind: RevivalGaveUp}).LogReason()) {
		t.Fatalf("adoption did not reach the revival gate: %s (%v)", log, err)
	}
}

func TestRevivalInputIncludesBusyEvidenceAndLifecycle(t *testing.T) {
	journalPath := filepath.Join(t.TempDir(), "worker.recovery.jsonl")
	journal, err := OpenWorkerRecoveryJournal(testJournalHome(t), journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	if err := journal.Record("active", "session", nil, true, "prompt"); err != nil {
		t.Fatal(err)
	}
	supervisor := &Supervisor{options: SupervisorOptions{AgentDir: t.TempDir()}}
	descriptor := WorkerDescriptor{Lifecycle: "failed", RecoveryJournalPath: journalPath}
	input := supervisor.revivalInput(descriptor, journal.GetLatest())
	if input.Lifecycle != "failed" || input.BusyRecordedAt == nil {
		t.Fatalf("revival input = %#v, want lifecycle and busy timestamp", input)
	}
	if veto := CheckRevival(input); veto == nil || veto.Kind != RevivalGaveUp {
		t.Fatalf("CheckRevival() = %#v, want give-up veto", veto)
	}
}

func TestRevivalGateMatchesRustBusyTimestampPresence(t *testing.T) {
	for _, tc := range []struct {
		name     string
		record   string
		wantVeto bool
	}{
		{name: "missing timestamp", record: `{"activeSessionId":"s","sessionId":"s","busy":true,"operation":"prompt"}`},
		{name: "invalid timestamp", record: `{"activeSessionId":"s","sessionId":"s","busy":true,"operation":"prompt","recordedAt":"invalid"}`, wantVeto: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
			dir := filepath.Join(home, "daemon-workers")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			journalPath := filepath.Join(dir, "worker.recovery.jsonl")
			if err := os.WriteFile(journalPath, []byte(tc.record+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			d, err := db.OpenHome(home)
			if err != nil {
				t.Fatal(err)
			}
			if err := importJournals(context.Background(), home, d); err != nil {
				t.Fatal(err)
			}
			supervisor := &Supervisor{options: SupervisorOptions{AgentDir: t.TempDir()}}
			records, err := ReadLatestWorkerRecords(testJournalHome(t), journalPath)
			if err != nil {
				t.Fatal(err)
			}
			input := supervisor.revivalInput(WorkerDescriptor{RecoveryJournalPath: journalPath}, records)
			veto := CheckRevival(input)
			if tc.wantVeto && (veto == nil || veto.Kind != RevivalStaleBusyEvidence) {
				t.Fatalf("CheckRevival() = %#v, want stale-busy veto", veto)
			}
			if !tc.wantVeto && veto != nil {
				t.Fatalf("CheckRevival() = %#v, want no veto", veto)
			}
		})
	}
}
