package daemon

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"path/filepath"
	"testing"
)

func TestStoppedWorkerDoesNotPublishCreateReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.json")
	worker := NewResidentWorker("worker", WorkerDescriptor{SessionFile: "old.jsonl"}, path)
	s := &Supervisor{}
	if err := s.PersistStopTombstone(t.Context(), worker); err != nil {
		t.Fatal(err)
	}
	response := DaemonResponse{Success: true, Data: map[string]any{"sessionFile": "replacement.jsonl"}}
	if err := s.finishWorkerCreateReplay(worker, response, ""); err == nil {
		t.Fatal("create replay accepted after stop")
	}
	if worker.RouteState().SessionReady || worker.DescriptorSnapshot().SessionFile != "old.jsonl" {
		t.Fatal("create replay changed the stopped session")
	}
}

func TestRelaunchCompactionDisclosureConsumesOnlyAfterPersistence(t *testing.T) {
	journal, err := OpenTerminalCompactionJournal(testJournalHome(t), filepath.Join(t.TempDir(), "compactions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	const active = "active-session"
	if err := journal.Declare(TerminalCompactionRecord{ActiveSessionID: active, Reason: "requested", DeclaredAt: "declared"}); err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{}
	if got := pendingCompactionDisclosure(journal, active, payload); got != active {
		t.Fatalf("disclosure session %q, want %q", got, active)
	}
	if _, ok := payload["interruptedCompaction"]; !ok {
		t.Fatal("create replay omitted pending compaction disclosure")
	}
	consumePersistedCompactionDisclosure(journal, active, false, func(string) {})
	if _, ok := journal.Pending(active); !ok {
		t.Fatal("unpersisted disclosure was consumed")
	}
	consumePersistedCompactionDisclosure(journal, active, true, func(string) {})
	if _, ok := journal.Pending(active); ok {
		t.Fatal("persisted disclosure remained pending")
	}
}

func TestGiveUpSettlesRecoveryEvidenceOnlyAfterOwnerDeathProof(t *testing.T) {
	journalPath := filepath.Join(t.TempDir(), "recovery.jsonl")
	journal, err := OpenWorkerRecoveryJournal(testJournalHome(t), journalPath)
	if err != nil {
		t.Fatal(err)
	}
	sessionFile := "session.jsonl"
	if err := journal.Record("active", "session", &sessionFile, true, "turn_started"); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}

	alive := true
	if RecoveryJournalOwnerIsGone(&alive, nil, nil) {
		t.Fatal("live owner without identity mismatch was considered gone")
	}
	if err := settleGiveUpRecoveryJournal(testJournalHome(t), journalPath, false); err != nil {
		t.Fatal(err)
	}
	journal, err = OpenWorkerRecoveryJournal(testJournalHome(t), journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if records := journal.GetLatest(); len(records) != 1 || !records[0].Busy {
		t.Fatalf("busy recovery evidence changed without owner-death proof: %#v", records)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}

	alive = false
	if !RecoveryJournalOwnerIsGone(&alive, nil, nil) {
		t.Fatal("dead owner was not proven gone")
	}
	if err := settleGiveUpRecoveryJournal(testJournalHome(t), journalPath, true); err != nil {
		t.Fatal(err)
	}
	journal, err = OpenWorkerRecoveryJournal(testJournalHome(t), journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	if records := journal.GetLatest(); len(records) != 1 || records[0].Busy || records[0].Operation != "worker_gave_up" {
		t.Fatalf("give-up did not settle recovery evidence: %#v", records)
	}
}

func TestCreateReplayPersistsReadyLifecycle(t *testing.T) {
	path := testDescriptorPath(t)
	id, file := "session", "replacement.jsonl"
	worker := NewResidentWorker("worker", WorkerDescriptor{Lifecycle: "starting", SessionFile: file, RootSessionID: &id, ConsecutiveFailures: 3}, path)
	s := &Supervisor{sessionBindings: newSessionBindingTable(), subscribers: NewSessionSubscribers()}
	s.RecordSessionBinding("old", &id, &file)
	response := DaemonResponse{Success: true, Data: map[string]any{"sessionFile": file}}
	if err := s.finishWorkerCreateReplay(worker, response, ""); err != nil {
		t.Fatal(err)
	}
	data, err := workerdescriptors.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	var persisted WorkerDescriptor
	if err := json.Unmarshal(data, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.Lifecycle != "ready" || persisted.ConsecutiveFailures != 3 {
		t.Fatalf("unexpected persisted replacement: %#v", persisted)
	}
	binding := s.sessionBindings.bindingFor("old")
	if binding == nil || binding.ActiveSessionID != "worker" {
		t.Fatalf("old session binding did not retarget to replacement: %#v", binding)
	}
}
