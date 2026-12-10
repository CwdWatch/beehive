package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestCancelOneOfTwoParkedPlainJobFires(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions", "session.jsonl")
	store := writeWorkerSavedSession(t, path, "test")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"type":"session_state","id":"state1","timestamp":"2026-01-01T00:00:00Z","state":{"status":"active"}}` + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.Store = store
	setCreatedForTest(w)
	mailbox, err := core.OpenMailbox(path + ".mailbox")
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	w.mailbox = mailbox
	job := core.AgentCronJob{ID: "job", Status: core.JobStatusActive, SessionID: store.Header.ID, SessionFile: path, Prompt: "prompt"}
	deadline, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	firstCtx, cancelFirst := context.WithCancel(deadline)
	defer cancelFirst()
	type result struct {
		outcome ScheduledJobOutcome
		err     error
	}
	first := make(chan result, 1)
	second := make(chan result, 1)
	start := func(ctx context.Context, results chan result) {
		go func() { outcome, err := w.QueueScheduledFire(ctx, job, ""); results <- result{outcome, err} }()
		select {
		case <-w.Work:
		case got := <-results:
			t.Fatalf("fire returned before parking: %+v", got)
		case <-deadline.Done():
			t.Fatal("fire did not park")
		}
	}
	start(firstCtx, first)
	start(deadline, second)
	var items []QueuedItem
	w.mutateCoreForTest(t, func(c *SessionCore) { items = append(items, c.followUpItems()...) })
	if len(items) != 2 {
		t.Fatal("expected two parked fires")
	}
	firstItem, secondItem := items[0], items[1]
	if firstItem.AdmissionID == nil || secondItem.AdmissionID == nil || *firstItem.AdmissionID == *secondItem.AdmissionID {
		t.Fatal("fires must have distinct admission IDs")
	}
	cancelFirst()
	select {
	case got := <-first:
		if got.outcome != ScheduledJobSkipped || !errors.Is(got.err, context.Canceled) {
			t.Fatalf("cancelled fire = %+v", got)
		}
	case <-deadline.Done():
		t.Fatal("cancelled fire did not return")
	}
	var remaining []QueuedItem
	w.mutateCoreForTest(t, func(c *SessionCore) { remaining = append(remaining, c.followUpItems()...) })
	if len(remaining) != 1 || remaining[0].AdmissionID == nil || *remaining[0].AdmissionID != *secondItem.AdmissionID {
		t.Fatalf("remaining queue = %+v, want second fire", remaining)
	}
	pending := mailbox.Pending()
	if !mailbox.Withdrawn(firstItem.InputID) || len(pending) != 1 || pending[0].ID != secondItem.InputID {
		t.Fatalf("mailbox after cancellation = %+v", pending)
	}
	select {
	case got := <-second:
		t.Fatalf("second fire returned before settle: %+v", got)
	default:
	}
	secondItem.Done <- TurnSettle{Kind: TurnCompleted}
	select {
	case got := <-second:
		if got.outcome != ScheduledJobRan || got.err != nil {
			t.Fatalf("second fire = %+v", got)
		}
	case <-deadline.Done():
		t.Fatal("second fire did not settle")
	}
}
