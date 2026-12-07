package core

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestLateReceiptPreservesRawToolResultDetails(t *testing.T) {
	row := agent.AgentMessage{ToolResult: &agent.ToolResultMessage{ToolCallID: "call", ToolName: "python_repl", Details: json.RawMessage(`{"status":"ok","count":9007199254740993,"sentAgentMessages":[{"id":"first"}]}`)}}
	sent := KernelSentAgentMessage{ID: "second", Message: "hello", DeliveryStatus: SentDelivered, Target: SentAgentMessageTarget{ActiveSessionID: "a", SessionID: "s"}}
	if !AppendSentAgentMessageToToolResult(&row, "call", sent) {
		t.Fatal("did not match")
	}
	raw, err := json.Marshal(row.ToolResult.Details)
	if err != nil {
		t.Fatal(err)
	}
	var details map[string]json.RawMessage
	if err := json.Unmarshal(raw, &details); err != nil {
		t.Fatal(err)
	}
	if string(details["status"]) != `"ok"` || string(details["count"]) != "9007199254740993" {
		t.Fatalf("lost original details: %s", raw)
	}
	var receipts []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(details["sentAgentMessages"], &receipts); err != nil || len(receipts) != 2 || receipts[0].ID != "first" || receipts[1].ID != "second" {
		t.Fatalf("lost receipts: %s (%v)", raw, err)
	}
}
