package daemon

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestHeartbeatWithdrawalPersistsWithUnrelatedNoticeAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	inbox := core.OpenSessionInbox(dir)
	engine := &AgentSessionEngine{inbox: inbox}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, engine)
	heartbeat := "job"
	peer := "peer"
	for _, notice := range []core.InboxNotice{
		{Class: core.InboxClassHeartbeat, Sender: &heartbeat, Text: "fire"},
		{Class: core.InboxClassAgentMessage, Sender: &peer, Text: "keep"},
	} {
		if _, err := worker.AdmitInboxNotice(inbox, engine, notice, LaneSteering, nil); err != nil {
			t.Fatal(err)
		}
	}
	if removed, err := worker.WithdrawHeartbeat(heartbeat); err != nil || !removed {
		t.Fatalf("heartbeat was not withdrawn: %v", err)
	}
	want := inbox.WaitingMessages()
	if len(want) != 1 || want[0].Class != core.InboxClassAgentMessage || want[0].Text != "keep" {
		t.Fatalf("remaining messages: %#v", want)
	}
	if got := worker.Core.steeringItems(); len(got) != 1 || !strings.Contains(got[0].Message, "; 1 unread.") {
		t.Fatalf("wake after withdrawal: %#v", got)
	}
	reopened := core.OpenSessionInbox(dir)
	gotJSON, err := json.Marshal(reopened.WaitingMessages())
	if err != nil {
		t.Fatal(err)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("replayed messages = %s, want %s", gotJSON, wantJSON)
	}
}
