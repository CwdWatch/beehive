package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestScheduledFireRetrySameDispatchAfterReopen(t *testing.T) {
	dir := t.TempDir()
	session := filepath.Join(dir, "session.jsonl")
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store := NewSessionFile(dir, nil, 0)
	store.Path = session
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Append(context.Background(), core.SessionIDFromRef(session), `{"type":"session_state","id":"state1","timestamp":"2026-01-01T00:00:00Z","state":{"status":"active"}}`); err != nil {
		t.Fatal(err)
	}
	mailbox, steering, followUp, err := openTestInputMailbox(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.Store, w.mailbox = store, mailbox
	w.Core.setQueues(steering, followUp)
	setCreatedForTest(w)
	job := core.AgentCronJob{ID: "job", Status: core.JobStatusActive, SessionID: store.Header.ID, SessionFile: session, Prompt: "scheduled"}
	ctx := scheduledDeadlineContext{done: make(chan struct{})}
	close(ctx.done)
	if _, err := w.QueueScheduledFire(ctx, job, "dispatch"); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	mailbox, steering, followUp, err = openTestInputMailbox(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	w = NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.Store, w.mailbox = store, mailbox
	w.Core.setQueues(steering, followUp)
	setCreatedForTest(w)
	if _, err := w.QueueScheduledFire(ctx, job, "dispatch"); err != nil {
		t.Fatal(err)
	}
	if len(w.Core.followUpItems()) != 1 || len(mailbox.Pending()) != 1 {
		t.Fatalf("dispatch replayed: queue=%+v pending=%+v", w.Core.followUpItems(), mailbox.Pending())
	}
}

func TestScheduledFireRefusesFailedMailbox(t *testing.T) {
	dir := t.TempDir()
	session := filepath.Join(dir, "session.jsonl")
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store := NewSessionFile(dir, nil, 0)
	store.Path = session
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Append(context.Background(), core.SessionIDFromRef(session), `{"type":"session_state","id":"state1","timestamp":"2026-01-01T00:00:00Z","state":{"status":"active"}}`); err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.Store = store
	setCreatedForTest(w)
	mailbox, err := openTestMailbox(filepath.Join(dir, "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	w.mailbox = mailbox
	source, key := "heartbeat", "heartbeat:job"
	done := make(chan TurnSettle, 1)
	existing := QueuedItem{InputID: "old-fire", Message: "existing", QueueKey: &key, Done: done}
	if _, err := w.acceptQueueInputLocked(&existing, LaneSteering); err != nil {
		t.Fatal(err)
	}
	w.Core.setQueue(LaneSteering, []QueuedItem{existing})
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := scheduledDeadlineContext{done: make(chan struct{})}
	close(ctx.done)
	_, err = w.QueueScheduledFire(ctx, core.AgentCronJob{ID: "job", Source: &source, Status: core.JobStatusActive, SessionID: store.Header.ID, SessionFile: session, Prompt: "check"}, "")
	if err == nil {
		t.Fatal("fire accepted despite mailbox failure")
	}
	if len(w.Core.steeringItems()) != 1 || w.Core.steeringItems()[0].Message != "existing" {
		t.Fatalf("queue changed: %+v", w.Core.steeringItems())
	}
	if pending := mailbox.Pending(); len(pending) != 1 || pending[0].ID != "old-fire" {
		t.Fatalf("pending inputs changed: %+v", pending)
	}
	select {
	case <-done:
		t.Fatal("existing fire settled")
	default:
	}
}

func TestScheduledFireRefusesFailedCheckpoint(t *testing.T) {
	dir := t.TempDir()
	session := filepath.Join(dir, "session.jsonl")
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store := NewSessionFile(dir, nil, 0)
	store.Path = session
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Append(context.Background(), core.SessionIDFromRef(session), `{"type":"session_state","id":"state1","timestamp":"2026-01-01T00:00:00Z","state":{"status":"active"}}`); err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: filepath.Join(dir, "recovery")}, nil)
	w.Core.Store = store
	setCreatedForTest(w)
	journal, err := w.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	defer w.closeRecoveryJournal()
	journal.home = filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(journal.home, nil, 0600); err != nil {
		t.Fatal(err)
	}
	source := "heartbeat"
	key := "heartbeat:job"
	done := make(chan TurnSettle, 1)
	w.Core.setQueue(LaneSteering, []QueuedItem{{Message: "existing", QueueKey: &key, Done: done}})
	ctx := scheduledDeadlineContext{done: make(chan struct{})}
	close(ctx.done)
	_, err = w.QueueScheduledFire(ctx, core.AgentCronJob{ID: "job", Source: &source, Status: core.JobStatusActive, SessionID: store.Header.ID, SessionFile: session, Prompt: "check"}, "")
	if err == nil {
		t.Fatal("fire accepted despite checkpoint failure")
	}
	if len(w.Core.steeringItems()) != 1 || w.Core.steeringItems()[0].Message != "existing" {
		t.Fatalf("queue changed: %+v", w.Core.steeringItems())
	}
	select {
	case <-done:
		t.Fatal("existing fire settled")
	default:
	}
}
