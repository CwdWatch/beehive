package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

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

func TestRevivalInputIncludesBusyEvidenceAndLifecycle(t *testing.T) {
	journalPath := filepath.Join(t.TempDir(), "worker.recovery.jsonl")
	journal, err := OpenWorkerRecoveryJournal(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	if err := journal.Record("active", "session", nil, true, "prompt"); err != nil {
		t.Fatal(err)
	}
	supervisor := &Supervisor{options: SupervisorOptions{AgentDir: t.TempDir()}}
	descriptor := WorkerDescriptor{Lifecycle: "failed", RecoveryJournalPath: journalPath}
	input := supervisor.revivalInput(descriptor, journal)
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
			journalPath := filepath.Join(t.TempDir(), "worker.recovery.jsonl")
			if err := os.WriteFile(journalPath, []byte(tc.record+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			supervisor := &Supervisor{options: SupervisorOptions{AgentDir: t.TempDir()}}
			input := supervisor.revivalInput(WorkerDescriptor{RecoveryJournalPath: journalPath}, nil)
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
