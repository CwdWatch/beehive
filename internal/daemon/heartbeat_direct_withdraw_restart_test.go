package daemon

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestScheduledFireRetrySameDispatchAfterReopen(t *testing.T) {
	dir := t.TempDir()
	session := filepath.Join(dir, "session.jsonl")
	store := writeWorkerSavedSession(t, session, "test")
	f, err := os.OpenFile(session, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"session_state","id":"state1","timestamp":"2026-01-01T00:00:00Z","state":{"status":"active"}}` + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	mailbox, steering, followUp, err := openInputMailbox(store, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	w.Core.Store, w.mailbox = store, mailbox
	w.Core.setQueues(steering, followUp)
	job := core.AgentCronJob{ID: "job", Status: core.JobStatusActive, SessionID: store.Header.ID, SessionFile: session, Prompt: "scheduled"}
	ctx := scheduledDeadlineContext{done: make(chan struct{})}
	close(ctx.done)
	if _, err := w.QueueScheduledFire(ctx, job, "dispatch"); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	mailbox, steering, followUp, err = openInputMailbox(store, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	w = NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	w.Core.Store, w.mailbox = store, mailbox
	w.Core.setQueues(steering, followUp)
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
	store := writeWorkerSavedSession(t, session, "test")
	f, err := os.OpenFile(session, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"session_state","id":"state1","timestamp":"2026-01-01T00:00:00Z","state":{"status":"active"}}` + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	w.Core.Store = store
	mailbox, err := core.OpenMailbox(filepath.Join(dir, "mailbox"))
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
	store := writeWorkerSavedSession(t, session, "test")
	f, err := os.OpenFile(session, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"session_state","id":"state1","timestamp":"2026-01-01T00:00:00Z","state":{"status":"active"}}` + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: filepath.Join(dir, "recovery")}, nil)
	setCreatedForTest(w)
	w.Core.Store = store
	journal, err := w.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	defer w.closeRecoveryJournal()
	journal.path = dir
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

func TestDirectHeartbeatWithdrawalAfterQueueRecovery(t *testing.T) {
	dir := t.TempDir()
	session := filepath.Join(dir, "session.jsonl")
	store := writeWorkerSavedSession(t, session, "test")
	f, err := os.OpenFile(session, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString(`{"type":"session_state","id":"state1","timestamp":"2026-01-01T00:00:00Z","state":{"status":"active"}}` + "\n"); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	config := WorkerConfig{AgentDir: dir, ActiveSessionID: "active", RecoveryJournalPath: filepath.Join(dir, "recovery.jsonl")}
	first := NewWorker(config, nil)
	setCreatedForTest(first)
	first.Core.Store = store
	if _, err := first.recoveryJournalLocked(); err != nil {
		t.Fatal(err)
	}
	source := "heartbeat"
	job := core.AgentCronJob{ID: "job", Source: &source, Status: core.JobStatusActive, SessionID: store.Header.ID, SessionFile: session, Prompt: "check"}
	ctx := scheduledDeadlineContext{done: make(chan struct{})}
	result := make(chan ScheduledJobOutcome, 1)
	go func() { outcome, _ := first.QueueScheduledFire(ctx, job, ""); result <- outcome }()
	select {
	case <-first.Work:
	case <-time.After(5 * time.Second):
		t.Fatal("fire did not enqueue")
	}
	close(ctx.done)
	select {
	case outcome := <-result:
		if outcome != ScheduledJobRan {
			t.Fatalf("outcome: %v", outcome)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fire did not settle")
	}
	if len(first.Core.steeringItems()) != 1 || first.Core.steeringItems()[0].AdmissionID == nil {
		t.Fatalf("initial queue: %+v", first.Core.steeringItems())
	}
	first.Core.QueuedInputSuspended = true
	first.Core.setQueue(LaneFollowUp, []QueuedItem{{Message: "unrelated", Priority: PriorityHuman, Policy: TurnQueued}})
	first.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "queue_suspended"})
	if err := first.closeRecoveryJournal(); err != nil {
		t.Fatal(err)
	}
	restarted := NewWorker(config, nil)
	journal, err := restarted.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	steering, follow, suspended, err := restoreQueueSnapshot(journal, "active")
	if err != nil || !suspended || len(steering) != 1 || len(follow) != 1 {
		t.Fatalf("recovery: steering=%+v follow=%+v suspended=%v err=%v", steering, follow, suspended, err)
	}
	if steering[0].AdmissionID != nil || steering[0].QueueKey == nil || *steering[0].QueueKey != "heartbeat:job" {
		t.Fatalf("recovered heartbeat: %+v", steering[0])
	}
	restarted.Core.setQueues(steering, follow)
	restarted.Core.QueuedInputSuspended = suspended
	restarted.RemoveQueuedHeartbeat(job, nil)
	if len(restarted.Core.steeringItems()) != 0 || len(restarted.Core.followUpItems()) != 1 || restarted.Core.followUpItems()[0].Message != "unrelated" {
		t.Fatalf("withdrawal: %+v", restarted.Core)
	}
	if err := restarted.closeRecoveryJournal(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenWorkerRecoveryJournal(config.RecoveryJournalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	steering, follow, suspended, err = restoreQueueSnapshot(reopened, "active")
	if err != nil || !suspended || len(steering) != 0 || len(follow) != 1 || follow[0].Message != "unrelated" {
		t.Fatalf("withdrawal recovery: steering=%+v follow=%+v suspended=%v err=%v", steering, follow, suspended, err)
	}
}
