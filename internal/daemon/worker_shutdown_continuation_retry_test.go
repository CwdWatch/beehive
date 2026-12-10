package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestShutdownRetryPersistsInterruptedTurn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.jsonl")
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: path}, nil)
	setCreatedForTest(w)
	mailboxPath := filepath.Join(filepath.Dir(path), "mailbox")
	var err error
	w.mailbox, err = core.OpenMailbox(mailboxPath)
	if err != nil {
		t.Fatal(err)
	}
	w.Core.Busy = true
	done := make(chan struct{})
	w.runnerDone = done
	w.turnCancel = func() {
		w.lockCore()
		w.Core.Busy = false
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		w.unlockCore()
	}
	request := json.RawMessage(`{"daemonShutdown":true}`)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if response := w.HandleShutdown(ctx, request); response.Success {
		t.Fatal("shutdown succeeded before runner stopped")
	}
	close(done)
	if response := w.HandleShutdown(context.Background(), request); !response.Success {
		t.Fatalf("shutdown retry: %+v", response)
	}
	mailbox, err := core.OpenMailbox(mailboxPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	pending := mailbox.Pending()
	if len(pending) != 1 {
		t.Fatalf("restart inputs: %+v", pending)
	}
	var item WorkerQueueItemRecord
	if err := json.Unmarshal(pending[0].Message, &item); err != nil {
		t.Fatal(err)
	}
	if item.Message != restartContinuationPrompt {
		t.Fatalf("restart input: %+v", item)
	}
}
