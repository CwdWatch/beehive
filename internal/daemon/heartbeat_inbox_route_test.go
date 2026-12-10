package daemon

import (
	"context"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestQueueHooksHeartbeatDurableInboxAdmission(t *testing.T) {
	for _, tc := range []struct {
		name          string
		first, second core.DeliveryMode
		want          Lane
	}{
		{"steering coalesces", core.DeliveryModeSteer, core.DeliveryModeSteer, LaneSteering},
		{"follow-up coalesces", core.DeliveryModeFollowUp, core.DeliveryModeFollowUp, LaneFollowUp},
		{"steering promotes follow-up", core.DeliveryModeFollowUp, core.DeliveryModeSteer, LaneSteering},
		{"follow-up retains steering", core.DeliveryModeSteer, core.DeliveryModeFollowUp, LaneSteering},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			engine := &AgentSessionEngine{config: AgentEngineConfig{CWD: dir, AgentDir: dir, CronStore: &KernelCronWiring{Store: core.NewSessionArtifactCronJobStore()}}, lifecycle: NewEngineLifecycle(dir)}
			inbox := core.OpenSessionInbox(dir + "/inbox")
			engine.SetInbox(inbox)
			worker := NewWorker(WorkerConfig{ActiveSessionID: "active", AgentDir: dir}, engine)
			setCreatedForTest(worker)
			worker.Core.Busy = true
			if worker.scheduled == nil {
				t.Fatal("worker did not wire scheduled jobs")
			}
			hooks := worker.scheduled.hooks
			source := "heartbeat"
			for i, mode := range []core.DeliveryMode{tc.first, tc.second} {
				id, prompt := "first", "first prompt"
				if i == 1 {
					id, prompt = "second", "second prompt"
				}
				job := core.AgentCronJob{ID: id, Source: &source, Status: core.JobStatusActive, Prompt: prompt, DeliveryMode: &mode}
				outcome, err := hooks.QueueScheduledFire(context.Background(), job, "")
				if err != nil || outcome != ScheduledJobRan {
					t.Fatalf("fire %s: outcome=%v err=%v", id, outcome, err)
				}
			}
			reopened := core.OpenSessionInbox(dir + "/inbox")
			if err := reopened.PersistenceError(); err != nil {
				t.Fatalf("reopen inbox: %s", *err)
			}
			messages := reopened.WaitingMessages()
			if len(messages) != 2 || messages[0].Class != core.InboxClassHeartbeat || messages[0].Sender == nil || *messages[0].Sender != "first" || !strings.HasSuffix(messages[0].Text, "\n\nfirst prompt") || messages[1].Class != core.InboxClassHeartbeat || messages[1].Sender == nil || *messages[1].Sender != "second" || !strings.HasSuffix(messages[1].Text, "\n\nsecond prompt") {
				t.Fatalf("durable messages = %#v", messages)
			}
			steering, followUp := worker.Core.steeringItems(), worker.Core.followUpItems()
			var lane, other []QueuedItem
			if tc.want == LaneSteering {
				lane, other = steering, followUp
			} else {
				lane, other = followUp, steering
			}
			if len(lane) != 1 || len(other) != 0 || lane[0].QueueKey == nil || *lane[0].QueueKey != InboxArrivalQueueKey {
				t.Fatalf("wake queues: steering=%#v follow-up=%#v", steering, followUp)
			}
		})
	}
}
