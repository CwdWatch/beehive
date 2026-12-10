package daemon

import (
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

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
