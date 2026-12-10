package daemon

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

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
