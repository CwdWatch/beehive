package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestHeartbeatWithdrawalWaitsForSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	key := "heartbeat:job"
	worker.Core.setQueue(LaneSteering, []QueuedItem{{QueueKey: &key}})
	ctx, cancel := context.WithCancel(context.Background())
	loop := newSessionLoop(ctx, worker.Core)
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	entered, unblock := make(chan struct{}), make(chan struct{})
	barrier := make(chan error, 1)
	go func() {
		barrier <- loop.Do(context.Background(), func(*SessionCore) error { close(entered); <-unblock; return nil })
	}()
	<-entered
	done := make(chan bool, 1)
	go func() { removed, _ := worker.withdrawHeartbeat("job", withdrawAllHeartbeatRows); done <- removed }()
	var early, removed bool
	select {
	case removed = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		removed = <-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("heartbeat withdrawal bypassed session loop")
	}
	if !removed {
		t.Fatal("heartbeat was not withdrawn")
	}
}

func TestHeartbeatWithdrawalLeavesRunningFirePending(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	mailbox, err := openTestMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	worker.mailbox = mailbox
	key := "heartbeat:job"
	running := QueuedItem{InputID: "running", Message: "running", QueueKey: &key}
	queued := QueuedItem{InputID: "queued", Message: "queued", QueueKey: &key}
	if _, err := worker.acceptQueueInputLocked(&running, LaneSteering); err != nil {
		t.Fatal(err)
	}
	if _, err := worker.acceptQueueInputLocked(&queued, LaneSteering); err != nil {
		t.Fatal(err)
	}
	worker.Core.setQueue(LaneSteering, []QueuedItem{queued})
	if removed, err := worker.withdrawHeartbeat("job", withdrawAllHeartbeatRows); err != nil || !removed {
		t.Fatalf("withdrawal: %v, %v", removed, err)
	}
	pending := mailbox.Pending()
	if len(pending) != 1 || pending[0].ID != "running" || !mailbox.Withdrawn("queued") {
		t.Fatalf("wrong inputs withdrawn: %+v", pending)
	}
}

func TestHeartbeatWithdrawalReportsCheckpointFailure(t *testing.T) {
	dir := t.TempDir()
	inbox := core.NewMemorySessionInbox()
	engine := &AgentSessionEngine{inbox: inbox}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session", AgentDir: dir, RecoveryJournalPath: filepath.Join(dir, "recovery")}, engine)
	journal, err := worker.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	defer worker.closeRecoveryJournal()
	badHome := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(badHome, nil, 0600); err != nil {
		t.Fatal(err)
	}
	journal.home = badHome
	job := "job"
	inbox.Push(core.InboxNotice{Class: core.InboxClassHeartbeat, Sender: &job, Text: "pending"}, 1)
	if _, err := worker.WithdrawHeartbeat(job); err == nil {
		t.Fatal("checkpoint error was swallowed")
	}
}

func TestHeartbeatWithdrawalRefusesFailedMailbox(t *testing.T) {
	inbox := core.NewMemorySessionInbox()
	engine := &AgentSessionEngine{inbox: inbox}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, engine)
	mailbox, err := openTestMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	worker.mailbox = mailbox
	job := "job"
	if _, err := worker.AdmitInboxNotice(inbox, engine, core.InboxNotice{Class: core.InboxClassHeartbeat, Sender: &job, Text: "must remain"}, LaneSteering, nil); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	if removed, err := worker.WithdrawHeartbeat(job); err == nil || removed {
		t.Fatal("withdrawal succeeded with failed mailbox")
	}
	if count, _, _ := inbox.Count(); count != 1 {
		t.Fatalf("heartbeat lost after failed withdrawal: %d", count)
	}
}

func TestScheduledHeartbeatWithdrawalRefreshesInboxWake(t *testing.T) {
	inbox := core.NewMemorySessionInbox()
	engine := &AgentSessionEngine{inbox: inbox}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, engine)
	hooks := NewQueueHooks(worker)
	hooks.SetHeartbeatInboxRoute(worker)
	source := "heartbeat"
	jobs := []core.AgentCronJob{{ID: "first", Source: &source}, {ID: "second", Source: &source}}
	for _, job := range jobs {
		id := job.ID
		if _, err := worker.AdmitInboxNotice(inbox, engine, core.InboxNotice{Class: core.InboxClassHeartbeat, Sender: &id, Text: id}, LaneSteering, nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := worker.Core.steeringItems(); len(got) != 1 || !strings.Contains(got[0].Message, "; 2 unread.") {
		t.Fatalf("initial wake: %#v", got)
	}
	hooks.RemoveQueuedHeartbeat(jobs[0])
	waiting := inbox.WaitingMessages()
	if len(waiting) != 1 || waiting[0].Sender == nil || *waiting[0].Sender != "second" {
		t.Fatalf("withdrawal changed wrong notices: %#v", waiting)
	}
	if got := worker.Core.steeringItems(); len(got) != 1 || !strings.Contains(got[0].Message, "; 1 unread.") {
		t.Fatalf("wake was not refreshed: %#v", got)
	}
	hooks.RemoveQueuedHeartbeat(jobs[1])
	if got := inbox.WaitingMessages(); len(got) != 0 {
		t.Fatalf("notices remain: %#v", got)
	}
	if len(worker.Core.steeringItems()) != 0 || len(worker.Core.followUpItems()) != 0 {
		t.Fatalf("empty inbox retained a wake: steering=%#v follow-up=%#v", worker.Core.steeringItems(), worker.Core.followUpItems())
	}
}
