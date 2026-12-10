package daemon

import (
	"context"
	"path/filepath"
	"testing"
)

func TestTerminalCompactionConcurrentWriters(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	path := filepath.Join(home, "daemon-workers", "compaction-supervision.jsonl")
	a, err := OpenTerminalCompactionJournal(testJournalHome(t), path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := OpenTerminalCompactionJournal(testJournalHome(t), path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err = a.Declare(TerminalCompactionRecord{ActiveSessionID: "a", Reason: "threshold"}); err != nil {
		t.Fatal(err)
	}
	if err = b.Declare(TerminalCompactionRecord{ActiveSessionID: "b", Reason: "threshold"}); err != nil {
		t.Fatal(err)
	}
	if err = a.Consume("a"); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Pending("b"); !ok {
		t.Fatal("concurrent declaration lost")
	}
}

func TestRealCompactionEndRemovesTerminalJournalRecord(t *testing.T) {
	journal, err := OpenTerminalCompactionJournal(testJournalHome(t), filepath.Join(t.TempDir(), "compactions.jsonl"))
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
	reopened, err := OpenTerminalCompactionJournal(testJournalHome(t), journal.path)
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
