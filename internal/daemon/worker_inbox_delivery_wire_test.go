package daemon

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestChildTurnNoticeAfterSiblingInbox(t *testing.T) {
	for _, tc := range []struct {
		name, priority, sender string
		wantNotice             bool
	}{
		{"sibling high", "high", `{"sessionName":"speed","parentSessionId":"parent"}`, false},
		{"sibling default", "default", `{"sessionName":"speed","parentActiveSessionId":"parent-active"}`, false},
		{"parent", "high", `{"sessionId":"parent","activeSessionId":"parent-active"}`, true},
		{"unknown", "high", `{"sessionName":"speed"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
			engine := &AgentSessionEngine{config: AgentEngineConfig{CWD: dir, AgentDir: dir}}
			engine.SetInbox(core.NewMemorySessionInbox())
			worker := NewWorker(WorkerConfig{ActiveSessionID: "child", AgentDir: dir, RecoveryJournalPath: dir + "/recovery.jsonl"}, engine)
			worker.Core.ParentSessionID = inboxStringPtr("parent")
			worker.Core.ParentActiveSessionID = inboxStringPtr("parent-active")
			worker.Core.RLMChildID = inboxStringPtr("sub-child")
			worker.recoveryJournalReady = true
			defer worker.closeRecoveryJournal()
			setCreatedForTest(worker)
			payload := json.RawMessage(`{"message":"Shared job started","priority":"` + tc.priority + `","sender":` + tc.sender + `}`)
			if response := worker.HandleWorkerDeliverMessage(payload); !response.Success {
				t.Fatalf("delivery: %+v", response)
			}
			items := worker.Core.steeringItems()
			if len(items) != 1 {
				t.Fatalf("got %d queued messages", len(items))
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(items[0].CustomMessage, &fields); err != nil {
				t.Fatal(err)
			}
			rows := []SessionStoreEntry{
				{Type: "custom_message", Fields: fields},
				{Type: "message", ID: "answer", Fields: map[string]json.RawMessage{"message": json.RawMessage(`{"role":"assistant","stopReason":"stop","content":"Acknowledged"}`)}},
			}
			for _, recovery := range []bool{false, true} {
				if _, _, got := pendingChildTurnNotice(rows, recovery); got != tc.wantNotice {
					t.Errorf("recovery=%t parent notice=%t want %t", recovery, got, tc.wantNotice)
				}
			}
		})
	}
}

func TestDurableInboxDeliveryIncludesNamedTargetAndMetadata(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store := NewSessionFile(dir, nil, 0)
	store.Path = store.Header.ID
	store.AppendSessionInfo("receiver")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	engine := &AgentSessionEngine{config: AgentEngineConfig{CWD: dir, AgentDir: dir}}
	inbox := core.OpenSessionInbox(dir)
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active", AgentDir: dir}, engine)
	worker.Core.Store = store
	setCreatedForTest(worker)
	response := worker.HandleWorkerDeliverMessage(json.RawMessage(`{"message":"hello","priority":"low","inboxOnly":true,"sender":{"sessionName":"child","parentActiveSessionId":"active"}}`))
	if !response.Success {
		t.Fatalf("delivery: %+v", response)
	}
	var receipt struct {
		ID     string `json:"id"`
		Target struct {
			SessionName string `json:"sessionName"`
			SessionID   string `json:"sessionId"`
		} `json:"target"`
	}
	if err := json.Unmarshal(response.Data.(json.RawMessage), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.Target.SessionName != "receiver" || receipt.Target.SessionID != store.Header.ID {
		t.Fatalf("target: %+v", receipt.Target)
	}
	waiting := inbox.WaitingMessages()
	if len(waiting) != 1 {
		t.Fatalf("inbox: %+v", waiting)
	}
	data, err := json.Marshal(waiting[0].Meta)
	if err != nil {
		t.Fatal(err)
	}
	var meta struct {
		ID           string         `json:"id"`
		Priority     string         `json:"priority"`
		Relationship string         `json:"relationship"`
		From         map[string]any `json:"from"`
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.ID != receipt.ID || meta.Priority != "low" || meta.Relationship != "child" || meta.From["sessionName"] != "child" {
		t.Fatalf("metadata: %+v", meta)
	}
}
