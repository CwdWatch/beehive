package core

import (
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
