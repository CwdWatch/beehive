package daemon

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestHeartbeatAcceptanceSurvivesInboxAndQueueRestart(t *testing.T) {
	dir := t.TempDir()
	inboxPath := filepath.Join(dir, "inbox")
	journalPath := filepath.Join(dir, "recovery.jsonl")
	inbox := core.OpenSessionInbox(inboxPath)
	engine := &AgentSessionEngine{config: AgentEngineConfig{CWD: dir, AgentDir: dir, CronStore: &KernelCronWiring{Store: core.NewSessionArtifactCronJobStore()}}, lifecycle: NewEngineLifecycle(dir)}
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active", AgentDir: dir, RecoveryJournalPath: journalPath}, engine)
	setCreatedForTest(worker)
	worker.Core.Busy = true
	marker := "pending"
	for range core.DefaultAgentMessageMaxPendingPerSession {
		worker.Core.setQueue(LaneFollowUp, append(worker.Core.followUpItems(), QueuedItem{Message: "pending agent message", AgentMessage: &marker}))
	}
	_, err := worker.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	worker.recoveryJournalReady = true
	source := "heartbeat"
	mode := core.DeliveryModeSteer
	job := core.AgentCronJob{ID: "heartbeat-1", Source: &source, Status: core.JobStatusActive, Prompt: "check progress", DeliveryMode: &mode}
	outcome, err := worker.scheduled.hooks.QueueScheduledFire(context.Background(), job, "")
	if err != nil {
		t.Fatalf("fire: %v", err)
	}
	if err := worker.closeRecoveryJournal(); err != nil {
		t.Fatal(err)
	}

	reopenedInbox := core.OpenSessionInbox(inboxPath)
	if err := reopenedInbox.PersistenceError(); err != nil {
		t.Fatalf("reopen inbox: %s", *err)
	}
	messages := reopenedInbox.WaitingMessages()
	reopenedJournal, err := OpenWorkerRecoveryJournal(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopenedJournal.Close()
	steering, follow, _, err := restoreQueueSnapshot(reopenedJournal, "active")
	if err != nil {
		t.Fatal(err)
	}
	if outcome != ScheduledJobRan {
		t.Fatalf("healthy journal rejected heartbeat: %v", outcome)
	}
	if len(messages) != 1 || messages[0].Sender == nil || *messages[0].Sender != job.ID || !strings.HasSuffix(messages[0].Text, "\n\n"+job.Prompt) {
		t.Fatalf("accepted heartbeat missing from reopened inbox: %#v", messages)
	}
	if len(steering) != 1 || len(follow) != core.DefaultAgentMessageMaxPendingPerSession || steering[0].QueueKey == nil || *steering[0].QueueKey != InboxArrivalQueueKey {
		t.Fatalf("accepted heartbeat missing wake after restart: steering=%#v follow=%#v", steering, follow)
	}
}
