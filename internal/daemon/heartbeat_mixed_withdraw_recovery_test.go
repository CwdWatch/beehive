package daemon

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

// This checks the completed withdrawal and its recovery state, not its timing or atomicity.
func TestMixedHeartbeatWithdrawalRecoveryKeepsUnrelatedRows(t *testing.T) {
	dir := t.TempDir()
	config := WorkerConfig{ActiveSessionID: "session", RecoveryJournalPath: filepath.Join(dir, "recovery.jsonl")}
	inbox := core.OpenSessionInbox(dir)
	engine := &AgentSessionEngine{inbox: inbox}
	worker := NewWorker(config, engine)
	if _, err := worker.recoveryJournalLocked(); err != nil {
		t.Fatal(err)
	}
	source, jobID, otherID := "heartbeat", "target", "other"
	job := core.AgentCronJob{ID: jobID, Source: &source}
	for _, notice := range []core.InboxNotice{
		{Class: core.InboxClassHeartbeat, Sender: &jobID, Text: "target inbox"},
		{Class: core.InboxClassHeartbeat, Sender: &otherID, Text: "other inbox"},
	} {
		if _, err := worker.AdmitInboxNotice(inbox, engine, notice, LaneSteering, nil); err != nil {
			t.Fatal(err)
		}
	}
	targetKey, otherKey := "heartbeat:target", "heartbeat:other"
	worker.Core.setQueue(LaneSteering, append(worker.Core.steeringItems(), QueuedItem{Message: "target steering", QueueKey: &targetKey, Policy: TurnQueued}, QueuedItem{Message: "keep steering", QueueKey: &otherKey, Policy: TurnQueued}))
	worker.Core.setQueue(LaneFollowUp, append(worker.Core.followUpItems(), QueuedItem{Message: "target follow", QueueKey: &targetKey, Policy: TurnQueued}, QueuedItem{Message: "keep follow", Priority: PriorityHuman, Policy: TurnQueued}))
	worker.Core.QueuedInputSuspended = true
	worker.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "mixed_fixture"})
	hooks := NewQueueHooks(worker)
	hooks.SetHeartbeatInboxRoute(worker)
	hooks.RemoveQueuedHeartbeat(job)
	waiting := inbox.WaitingMessages()
	if len(waiting) != 1 || waiting[0].Sender == nil || *waiting[0].Sender != otherID || waiting[0].Text != "other inbox" {
		t.Fatalf("waiting: %#v", waiting)
	}
	check := func(steering, follow []QueuedItem, suspended bool) {
		t.Helper()
		if !suspended || len(steering) != 2 || len(follow) != 1 {
			t.Fatalf("queues: steering=%+v follow=%+v suspended=%v", steering, follow, suspended)
		}
		if steering[0].QueueKey == nil || *steering[0].QueueKey != InboxArrivalQueueKey || !strings.Contains(steering[0].Message, "; 1 unread.") || steering[1].Message != "keep steering" || steering[1].QueueKey == nil || *steering[1].QueueKey != otherKey || follow[0].Message != "keep follow" {
			t.Fatalf("wrong queue rows: steering=%+v follow=%+v", steering, follow)
		}
	}
	check(worker.Core.steeringItems(), worker.Core.followUpItems(), worker.Core.QueuedInputSuspended)
	if err := worker.closeRecoveryJournal(); err != nil {
		t.Fatal(err)
	}
	journal, err := OpenWorkerRecoveryJournal(config.RecoveryJournalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	steering, follow, suspended, err := restoreQueueSnapshot(journal, "session")
	if err != nil {
		t.Fatal(err)
	}
	check(steering, follow, suspended)
	reopened := core.OpenSessionInbox(dir).WaitingMessages()
	if len(reopened) != 1 || reopened[0].Sender == nil || *reopened[0].Sender != otherID || reopened[0].Text != "other inbox" {
		t.Fatalf("reopened inbox: %#v", reopened)
	}
}
