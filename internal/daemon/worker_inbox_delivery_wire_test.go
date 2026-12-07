package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestDurableInboxDeliveryIncludesNamedTargetAndMetadata(t *testing.T) {
	dir := t.TempDir()
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	store.AppendSessionInfo("receiver")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	engine := &AgentSessionEngine{config: AgentEngineConfig{CWD: dir, AgentDir: dir}}
	inbox := core.OpenSessionInbox(dir)
	engine.SetInbox(inbox)
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active", AgentDir: dir}, engine)
	worker.Core.Created = true
	worker.Core.Store = store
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
	data, err := os.ReadFile(filepath.Join(dir, core.InboxJournalFile))
	if err != nil {
		t.Fatal(err)
	}
	var row struct {
		Meta struct {
			ID           string         `json:"id"`
			Priority     string         `json:"priority"`
			Relationship string         `json:"relationship"`
			From         map[string]any `json:"from"`
		} `json:"meta"`
	}
	lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
	if err := json.Unmarshal(lines[len(lines)-1], &row); err != nil {
		t.Fatal(err)
	}
	if row.Meta.ID != receipt.ID || row.Meta.Priority != "low" || row.Meta.Relationship != "child" || row.Meta.From["sessionName"] != "child" {
		t.Fatalf("metadata: %+v", row.Meta)
	}
}
