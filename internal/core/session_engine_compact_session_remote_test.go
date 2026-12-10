package core

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestAttemptRemoteIncludesPreviousSummary(t *testing.T) {
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body = string(raw)
		_, _ = io.WriteString(w, `{"stop_reason":"compaction","content":[{"type":"compaction","content":"new summary"}],"usage":{"iterations":[{"input_tokens":5,"output_tokens":2}]}}`)
	}))
	defer server.Close()
	key := "test"
	digest := "stale harness digest"
	attempt := CompactionAttempt{PreviousCompaction: &types.CompactionEntry{Summary: "prior important context", HarnessDigest: &digest}}
	options := CompactOptions{Model: types.Model{ID: "claude", Api: "anthropic-messages", Provider: "anthropic", BaseURL: server.URL, MaxTokens: 1024}, APIKey: &key, Remote: &RemoteCompactionInputs{}}
	bill := &SummaryBill{}
	got, err := SummarizeAttempt(attempt, options, bill)
	if err != nil {
		t.Fatal(err)
	}
	if got.Entry.Summary != "new summary" || got.Entry.Remote == nil || !strings.Contains(body, "prior important context") {
		t.Fatalf("result = %#v, request = %s", got, body)
	}
	if got.Entry.Usage == nil || got.Entry.Usage.Input != 5 || got.Entry.Usage.Output != 2 {
		t.Fatalf("entry usage = %#v", got.Entry.Usage)
	}
	if strings.Contains(body, digest) {
		t.Fatalf("request includes stale harness digest: %s", body)
	}
	if usage := bill.Take(); usage == nil || usage.Usage.InputTokens != 5 || usage.Usage.OutputTokens != 2 {
		t.Fatalf("usage = %#v", usage)
	}
}

func TestRemoteCompactionAfterReopenIncludesToolTurn(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store := Persisted(dir, dir)
	kept, err := store.AppendMessage(types.AgentMessage{Raw: json.RawMessage(`{"role":"user","content":"retained context","timestamp":0}`)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.AppendCompaction(types.CompactionEntry{Summary: "prior summary", FirstKeptEntryID: kept, TokensBefore: 10, Remote: &types.RemoteCompaction{Provider: "anthropic", Model: "claude", Payload: json.RawMessage(`{"type":"compaction","content":"prior remote","signature":"synthetic-signature"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"role":"user","content":"inspect item","timestamp":1}`,
		`{"role":"assistant","content":[{"type":"toolCall","id":"call-1","name":"bash","arguments":{"command":"echo synthetic"}}],"api":"anthropic-messages","provider":"anthropic","model":"claude","stopReason":"toolUse","timestamp":2}`,
		`{"role":"toolResult","toolCallId":"call-1","toolName":"bash","content":[{"type":"text","text":"synthetic result"}],"isError":false,"timestamp":3}`,
		`{"role":"user","content":"next turn","timestamp":4}`,
	} {
		if _, err := store.AppendMessage(types.AgentMessage{Raw: json.RawMessage(raw)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.flushNow(); err != nil {
		t.Fatal(err)
	}
	reopened := OpenSession(dir, dir, store.SessionFile())
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body = string(raw)
		_, _ = io.WriteString(w, `{"stop_reason":"compaction","content":[{"type":"compaction","content":"new summary"}],"usage":{"iterations":[]}}`)
	}))
	defer server.Close()
	key := "test"
	options := CompactOptions{Model: types.Model{ID: "claude", Api: "anthropic-messages", Provider: "anthropic", BaseURL: server.URL, MaxTokens: 1024}, APIKey: &key, Remote: &RemoteCompactionInputs{}}
	attempt, err := PrepareAttempt(reopened, options)
	if err != nil {
		t.Fatal(err)
	}
	result := AttemptRemote(attempt, options, nil)
	if result == nil {
		t.Fatalf("no remote result; request %s", body)
	}
	for _, want := range []string{"synthetic-signature", "inspect item", "call-1", "echo synthetic", "synthetic result"} {
		if !strings.Contains(body, want) {
			t.Errorf("request missing %q: %s", want, body)
		}
	}
}
