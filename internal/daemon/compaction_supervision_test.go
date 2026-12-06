package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestCompactionAbortBroadcastsAndRetainsRetryWhenJournalWriteFails(t *testing.T) {
	t.Setenv("BEEHIVE_DAEMON_COMPACTION_ABORT_GRACE_MS", "1")
	dir := t.TempDir()
	journal, err := OpenTerminalCompactionJournal(filepath.Join(dir, "compactions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	// A directory at the journal path makes the append fail regardless of permissions.
	if err := os.Mkdir(journal.path, 0700); err != nil {
		t.Fatal(err)
	}
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	supervisor.compactionJournal = journal
	events := make(chan json.RawMessage, 1)
	supervisor.subscribers.register("session", "test", events)
	worker := NewResidentWorker("session", WorkerDescriptor{}, "")
	epoch := worker.Compaction().ArmAbortedFallback("session")
	supervisor.watchUnresolvedCompactionAbort(worker, epoch)
	select {
	case event := <-events:
		var frame struct {
			Event struct {
				Type    string
				Aborted bool
			}
		}
		if json.Unmarshal(event, &frame) != nil || frame.Event.Type != "compaction_end" || !frame.Event.Aborted {
			t.Fatalf("unexpected abort frame: %s", event)
		}
	default:
		t.Fatal("failed journal append suppressed the terminal frame")
	}
	if err := os.Remove(journal.path); err != nil {
		t.Fatal(err)
	}
	if record, ok := journal.Pending("session"); !ok || record.Reason != "manual" {
		t.Fatalf("declaration was not retryable: %+v, %v", record, ok)
	}
}

func TestTerminalCompactionJournalRejectsConcurrentWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "compactions.jsonl")
	first, err := OpenTerminalCompactionJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if second, err := OpenTerminalCompactionJournal(path); err == nil {
		_ = second.Close()
		t.Fatal("a second writer acquired the terminal compaction journal")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := OpenTerminalCompactionJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if err := first.Declare(TerminalCompactionRecord{ActiveSessionID: "late"}); err == nil {
		t.Fatal("closed writer could still append")
	}
}

func TestTerminalCompactionJournalRepairsTailBeforeNextAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "compactions.jsonl")
	const first = `{"version":1,"type":"terminal_compaction","activeSessionId":"first","reason":"manual","declaredAt":"2026-01-01T00:00:00Z"}`
	if err := os.WriteFile(path, []byte(first+"\n"+`{"activeSessionId":"interrupted`), 0600); err != nil {
		t.Fatal(err)
	}
	journal, err := OpenTerminalCompactionJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Declare(TerminalCompactionRecord{ActiveSessionID: "second", Reason: "threshold"}); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenTerminalCompactionJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	for _, id := range []string{"first", "second"} {
		if _, ok := reopened.Pending(id); !ok {
			t.Errorf("declaration %q lost after reopening", id)
		}
	}
}

func TestRealCompactionEndRemovesTerminalJournalRecord(t *testing.T) {
	journal, err := OpenTerminalCompactionJournal(filepath.Join(t.TempDir(), "compactions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	supervisor := &Supervisor{compactionJournal: journal}
	worker := NewResidentWorker("session", WorkerDescriptor{}, "")
	epoch := worker.Compaction().ArmAbortedFallback("session")
	if worker.Compaction().DeclareTerminalIfUnresolved(epoch) == nil {
		t.Fatal("fixture did not declare terminal run")
	}
	if err := journal.Declare(TerminalCompactionRecord{ActiveSessionID: "session", Reason: "manual"}); err != nil {
		t.Fatal(err)
	}
	if err := supervisor.ObserveWorkerCompactionEvent(context.Background(), worker, "session", "compaction_end", "manual"); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenTerminalCompactionJournal(journal.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if record, ok := reopened.Pending("session"); ok {
		t.Fatalf("settled compaction still has a durable declaration: %+v", record)
	}
}

func TestCompactionAbortFollowsDelayedStartWithoutRedeclaring(t *testing.T) {
	var state CompactionSupervision
	fallback := state.ArmAbortedFallback("fallback")
	real, carried := state.Arm("live", "threshold")
	if !carried {
		t.Fatal("start frame did not carry pending abort")
	}
	if got := state.DeclareTerminalIfUnresolved(fallback); got != nil {
		t.Fatalf("old watcher declared the replacement: %+v", got)
	}
	if got := state.DeclareTerminalIfUnresolved(real); got == nil || *got != (TerminalCompaction{ActiveSessionID: "live", Reason: "threshold"}) {
		t.Fatalf("delayed run lost the pending abort: %+v", got)
	}
	if epoch := state.ArmAbortedFallback("fallback"); epoch != 0 {
		t.Fatalf("fallback rearmed a terminal run: %d", epoch)
	}
	state.ObserveEnd()
	if epoch := state.ArmAbortedFallback("fallback"); epoch == 0 {
		t.Fatal("the real end did not clear the terminal run")
	}
}
