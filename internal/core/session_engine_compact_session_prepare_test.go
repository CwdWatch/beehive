package core

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestBranchSummaryReachesCompactionHistory(t *testing.T) {
	entry := FileEntry{Type: "branch_summary", Fields: types.OrderedObject{Values: map[string]json.RawMessage{
		"summary": json.RawMessage(`"work on the other branch"`),
		"fromId":  json.RawMessage(`"entry-1"`),
	}}}
	message := messageFromEntry(entry)
	if message == nil {
		t.Fatal("branch summary was omitted")
	}
	got := SerializeSummaryConversation([]AgentMessage{message.Loop})
	if want := "[Branch summary]: work on the other branch"; got != want {
		t.Fatalf("history = %q, want %q", got, want)
	}
}

func TestEmptyBranchSummaryRemainsCompactionHistory(t *testing.T) {
	entry := FileEntry{Type: "branch_summary", Fields: types.OrderedObject{Values: map[string]json.RawMessage{
		"summary": json.RawMessage(`""`),
		"fromId":  json.RawMessage(`"entry-1"`),
	}}}
	message := messageFromEntry(entry)
	if message == nil || message.Role != "branchSummary" {
		t.Fatalf("empty branch summary omitted from compaction: %#v", message)
	}
}

func TestSessionContextMessagesToLoopReadsWireMessages(t *testing.T) {
	wire := json.RawMessage(`{"role":"user","content":[{"type":"text","text":"hello"}],"timestamp":7}`)
	messages := sessionContextMessagesToLoop([]types.AgentMessage{{Raw: wire}})
	if len(messages) != 1 || messages[0].RoleName() != "user" || messages[0].User == nil {
		t.Fatalf("converted messages = %#v", messages)
	}
}
