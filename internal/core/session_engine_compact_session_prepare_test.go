package core

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestPrepareCompactionIgnoresMetadataAfterCompaction(t *testing.T) {
	store := InMemory(t.TempDir())
	kept, err := store.AppendMessage(types.AgentMessage{Raw: json.RawMessage(`{"role":"user","content":"retained context","timestamp":0}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendCompaction(types.CompactionEntry{Summary: "prior summary", FirstKeptEntryID: kept}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendCustomMessage(IPYTHON_STATE_CUSTOM_TYPE, types.UserContent{Text: "kernel state"}, false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendModelChange("anthropic", "claude"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendThinkingLevelChange("high"); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareCompaction(store.RetainedEntries(), 100); err != CompactSkipAlreadyCompacted {
		t.Fatalf("metadata-only retry: got %v, want already compacted", err)
	}
	if _, err := store.AppendMessage(types.AgentMessage{Raw: json.RawMessage(`{"role":"user","content":"continue","timestamp":1}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareCompaction(store.RetainedEntries(), 100); err != nil {
		t.Fatalf("retry after new message: %v", err)
	}
}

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
