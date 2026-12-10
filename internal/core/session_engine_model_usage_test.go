package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/types"
)

func TestResponsesModelUsagePersistsAndReopens(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120,"input_tokens_details":{"cached_tokens":30,"cache_write_tokens":10}}}}

`))
	}))
	defer server.Close()
	model := ai.Model{ID: "synthetic", Api: ai.APIOpenAIResponses, Provider: "openai", Cost: types.ModelCost{Input: 1_000_000, Output: 1_000_000, CacheRead: 1_000_000, CacheWrite: 1_000_000}}
	writer, _ := ai.CreateAssistantMessageEventStream()
	reply, err := ai.StreamResponsesRequest(model, ai.StreamOptions{}, ai.ResponsesRequest{URL: server.URL, Params: map[string]any{"stream": true}}, writer)
	if err != nil {
		t.Fatal(err)
	}
	u := reply.Usage
	want := types.Usage{Input: 60, Output: 20, CacheRead: 30, CacheWrite: 10, TotalTokens: 120, Cost: types.UsageCost{Input: 60, Output: 20, CacheRead: 30, CacheWrite: 12.5, Total: 122.5}}
	if u != want {
		t.Fatalf("response usage = %+v, want %+v", u, want)
	}
	usage := NewModelUsage("side_question", model.Provider, model.ID, ModelTokenUsage{InputTokens: u.Input, OutputTokens: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, TotalTokens: u.TotalTokens, Cost: u.Cost})
	if usage == nil {
		t.Fatal("missing model usage")
	}
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	session := Persisted(dir, dir)
	store := NewSessionUsageStore(session)
	var billed []BilledRow
	if err := store.ObserveBilledRows(context.Background(), func(row BilledRow) { billed = append(billed, row) }); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendModelUsage(context.Background(), session.SessionID(), *usage); err != nil {
		t.Fatal(err)
	}
	wantRow := BilledRow{Usage: want, Model: &[2]string{model.Provider, model.ID}}
	if len(billed) != 1 || billed[0].Usage != want || billed[0].Model == nil || *billed[0].Model != *wantRow.Model {
		t.Fatalf("live billing = %+v", billed)
	}
	// A compaction bills only its own summary call, not the earlier model usage.
	compactionUsage := types.Usage{Input: 2, TotalTokens: 2, Cost: types.UsageCost{Input: 2, Total: 2}}
	entriesBefore := session.RetainedEntries()
	if _, err := session.AppendCompaction(types.CompactionEntry{Summary: "summary", FirstKeptEntryID: entriesBefore[len(entriesBefore)-1].ID, Usage: &compactionUsage}); err != nil {
		t.Fatal(err)
	}
	if len(billed) != 2 || billed[1].Usage != compactionUsage {
		t.Fatalf("live compaction billing = %+v", billed)
	}
	if err := session.flushNow(); err != nil {
		t.Fatal(err)
	}
	reopened := OpenSession(dir, dir, session.SessionFile())
	var replayed []BilledRow
	if err := NewSessionUsageStore(reopened).ObserveBilledRows(context.Background(), func(row BilledRow) { replayed = append(replayed, row) }); err != nil {
		t.Fatal(err)
	}
	if len(replayed) != 0 {
		t.Fatalf("reopening rebilled historical rows: %+v", replayed)
	}
	entries := reopened.RetainedEntries()
	var found []BilledRow
	for _, entry := range entries {
		if row := BilledFileEntry(mustMarshalEntry(entry)); row != nil {
			found = append(found, *row)
		}
	}
	if len(found) != 2 || found[0].Usage != want || found[0].Model == nil || *found[0].Model != *wantRow.Model || found[1].Usage != compactionUsage {
		t.Fatalf("reopened billing = %+v", found)
	}
}
