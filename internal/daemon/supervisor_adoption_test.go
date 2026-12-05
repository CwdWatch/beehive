package daemon

import (
	"path/filepath"
	"testing"
)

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
		{name: "reused pid", expectedStartID: &oldStart, currentStartID: &newStart, want: true},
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
