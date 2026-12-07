package ai

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestParseAnthropicCompactionReply(t *testing.T) {
	raw := json.RawMessage(`{"content":[{"type":"compaction","content":"summary","signature":"sig"}],"stop_reason":"compaction","usage":{"iterations":[{"input_tokens":144,"output_tokens":276}]}}`)
	id := "req"
	got, err := parseAnthropicCompactionReply(raw, &id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Summary == nil || *got.Summary != "summary" || got.Input != 144 || got.Output != 276 || string(got.Payload) != `{"type":"compaction","content":"summary","signature":"sig"}` {
		t.Fatalf("%+v", got)
	}
}

func TestParseAnthropicCompactionReplyAggregatesIterationsAndOmitsBlankSummary(t *testing.T) {
	raw := json.RawMessage(`{"content":[{"type":"compaction","content":"  ","signature":"sig"}],"stop_reason":"compaction","usage":{"iterations":[{"input_tokens":10,"output_tokens":20,"cache_read_input_tokens":3,"cache_creation_input_tokens":4},{"input_tokens":5,"output_tokens":6,"cache_read_input_tokens":7,"cache_creation_input_tokens":8}]}}`)
	got, err := parseAnthropicCompactionReply(raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := AnthropicCompactionReply{Payload: json.RawMessage(`{"type":"compaction","content":"  ","signature":"sig"}`), Input: 15, Output: 26, CacheRead: 10, CacheWrite: 12}
	if got.Summary != nil || got.Input != want.Input || got.Output != want.Output || got.CacheRead != want.CacheRead || got.CacheWrite != want.CacheWrite || string(got.Payload) != string(want.Payload) || got.RequestID != nil {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
func TestParseAnthropicCompactionReplyRequiresTerminalBlock(t *testing.T) {
	_, err := parseAnthropicCompactionReply(json.RawMessage(`{"content":[],"stop_reason":"max_tokens"}`), nil)
	if err == nil || err.Error() != "Anthropic returned no compaction block (stop_reason: max_tokens)" {
		t.Fatalf("%v", err)
	}
}

func TestParseAnthropicCompactionReplyIgnoresWronglyTypedFields(t *testing.T) {
	raw := json.RawMessage(`{"content":[{"type":"compaction","content":17,"signature":"sig"}],"stop_reason":"compaction","usage":{"iterations":[{"input_tokens":"wrong","output_tokens":4.5,"cache_read_input_tokens":3}]}}`)
	got, err := parseAnthropicCompactionReply(raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Summary != nil || got.Input != 0 || got.Output != 0 || got.CacheRead != 3 || string(got.Payload) != `{"type":"compaction","content":17,"signature":"sig"}` {
		t.Fatalf("unexpected parsed reply: %+v", got)
	}
}

func TestAnthropicCompactionReplayPreservesNestedProviderState(t *testing.T) {
	const payload = `{"type":"compaction","content":"summary","state":{"z":9007199254740993,"a":1}}`
	model := Model{ID: "claude-opus-4-6", Provider: "anthropic"}
	replay, err := json.Marshal(types.RemoteCompactionReplay{Remote: types.RemoteCompaction{Provider: model.Provider, Model: model.ID, Payload: json.RawMessage(payload)}})
	if err != nil {
		t.Fatal(err)
	}
	context := Context{Messages: []types.Message{{Role: "user", User: &types.UserMessage{Content: types.UserContent{Text: "summary"}, Rest: types.OrderedObject{Values: map[string]json.RawMessage{types.RemoteCompactionKey: replay}}}}}}
	messages := ConvertMessages(&context, &model, false, nil)
	got, err := json.Marshal(messages)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"content":[` + payload + `],"role":"assistant"}]`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestAnthropicStreamReplaysRemoteCompactionWithBeta(t *testing.T) {
	const modelID = "claude-opus-4-6"
	payload := json.RawMessage(`{"type":"compaction","signature":"sig"}`)
	extraText := "summary"
	replay, err := json.Marshal(types.RemoteCompactionReplay{
		Remote:    types.RemoteCompaction{Provider: "anthropic", Model: modelID, Payload: payload},
		ExtraText: &extraText,
	})
	if err != nil {
		t.Fatal(err)
	}
	user := &types.UserMessage{
		Content: types.UserContent{Text: extraText},
		Rest:    types.OrderedObject{Values: map[string]json.RawMessage{types.RemoteCompactionKey: replay}},
	}
	context := Context{Messages: []types.Message{{Role: "user", User: user}}}
	model := Model{ID: modelID, Api: "anthropic-messages", Provider: "anthropic", BaseURL: ""}
	if !replaysRemoteCompaction(&model, &context) {
		t.Fatal("same-model compaction was not recognized")
	}
	other := model
	other.ID = "claude-sonnet-4-6"
	if replaysRemoteCompaction(&other, &context) {
		t.Fatal("compaction from a different model was recognized")
	}

	var beta string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		beta = r.Header.Get("anthropic-beta")
		w.Header().Set("Content-Type", "text/event-stream")
	}))
	defer server.Close()
	model.BaseURL = server.URL
	key := "test-key"
	_, _ = streamAnthropic(model, context, &AnthropicOptions{Base: StreamOptions{APIKey: &key}}).Wait()
	if !strings.Contains(beta, compactionBeta) {
		t.Fatalf("anthropic-beta = %q, expected compaction beta", beta)
	}
}
