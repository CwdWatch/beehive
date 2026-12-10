package daemon

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestInFlightRecoveryDoesNotRepeatPendingOrCompletedInput(t *testing.T) {
	for _, completed := range []bool{false, true} {
		t.Run(map[bool]string{false: "not yet delivered", true: "already completed"}[completed], func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv(AgentDirEnv, dir)
			store := NewSessionFile(dir, nil, 0)
			store.Path = store.Header.ID
			if err := store.Rewrite(); err != nil {
				t.Fatal(err)
			}
			journal, err := OpenWorkerRecoveryJournal(testJournalHome(t), filepath.Join(dir, "journal"))
			if err != nil {
				t.Fatal(err)
			}
			defer journal.Close()
			mailbox, err := openTestMailbox(filepath.Join(dir, "mailbox"))
			if err != nil {
				t.Fatal(err)
			}
			defer mailbox.Close()
			input := core.Input{ID: "input", Kind: "queue", Lane: "steering", Message: json.RawMessage(`{}`)}
			if err := mailbox.Accept(&input); err != nil {
				t.Fatal(err)
			}
			if err := journal.RecordTurn("active", store.Header.ID, &store.Path, &WorkerTurnInFlight{ID: "turn", InputIDs: []string{input.ID}}, true, "turn_started"); err != nil {
				t.Fatal(err)
			}
			var steering []QueuedItem
			if completed {
				if _, err := store.PersistEntry("message", map[string]json.RawMessage{"message": json.RawMessage(`{"role":"user","content":"input"}`), "inputId": json.RawMessage(`"input"`)}, NowISO()); err != nil {
					t.Fatal(err)
				}
				if _, err := store.PersistEntry("message", map[string]json.RawMessage{"message": json.RawMessage(`{"role":"assistant","stopReason":"stop","content":"done"}`)}, NowISO()); err != nil {
					t.Fatal(err)
				}
				if err := mailbox.Delivered(input.ID); err != nil {
					t.Fatal(err)
				}
				// The input is outside the retained rows, so recovery must load history.
				store.Entries, store.byID, store.chain = nil, nil, nil
			} else {
				steering = []QueuedItem{{InputID: input.ID, Message: "input"}}
			}
			got, follow, err := recoverInFlightTurn(journal, "active", store, mailbox, steering, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(steering) || len(follow) != 0 {
				t.Fatalf("unexpected restart continuation: %+v / %+v", got, follow)
			}
			if journal.GetLatest()[0].InFlight != nil {
				t.Fatal("recovered turn marker was not cleared")
			}
		})
	}
}

func TestInFlightRecoveryUsesRetainedBranch(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(AgentDirEnv, dir)
	store := NewSessionFile(dir, nil, 0)
	store.Path = "missing-transcript"
	store.AppendEntry("message", map[string]json.RawMessage{"message": json.RawMessage(`{"role":"user","content":"input"}`), "inputId": json.RawMessage(`"input"`)}, NowISO())
	journal, err := OpenWorkerRecoveryJournal(testJournalHome(t), filepath.Join(dir, "journal"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	mailbox, err := openTestMailbox(filepath.Join(dir, "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if err := journal.RecordTurn("active", store.Header.ID, &store.Path, &WorkerTurnInFlight{ID: "turn", InputIDs: []string{"input"}}, true, "turn_started"); err != nil {
		t.Fatal(err)
	}
	steering, follow, err := recoverInFlightTurn(journal, "active", store, mailbox, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(steering) != 1 || steering[0].Message != restartContinuationPrompt || len(follow) != 0 {
		t.Fatalf("unexpected recovery: %+v / %+v", steering, follow)
	}
}
