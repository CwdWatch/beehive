package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func seedTranscript(t *testing.T, home, id, header, entries string) string {
	t.Helper()
	t.Setenv(AgentDirEnv, home)
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create(context.Background(), id, header); err != nil {
		t.Fatal(err)
	}
	if entries != "" {
		if err := store.Append(context.Background(), id, strings.Split(strings.TrimSpace(entries), "\n")...); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func TestContextUsageWire(t *testing.T) {
	window := uint64(100)
	branch := []SessionStoreEntry{{Type: "compaction"}}
	usage := ContextUsage(branch, &window)
	raw, err := json.Marshal(contextUsageWire(usage))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(raw), `{"tokens":null,"contextWindow":100,"percent":null}`; got != want {
		t.Fatalf("context usage = %s, want %s", got, want)
	}
}

func TestContextUsageEstimatesCompactedBranchUntilNewUsage(t *testing.T) {
	s := NewSessionFile("/work", nil, 0)
	s.AppendMessage(json.RawMessage(`{"role":"user","content":"discarded"}`), "")
	kept := s.AppendMessage(json.RawMessage(`{"role":"assistant","content":[{"type":"text","text":"kept"}],"api":"openai-completions","provider":"openai","model":"fixture","usage":{"input":80,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":80,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},"stopReason":"stop","timestamp":2}`), "")
	s.AppendEntry("compaction", map[string]json.RawMessage{"summary": mustJSON("12345678"), "firstKeptEntryId": mustJSON(kept)}, "")
	window := uint64(100)
	check := func(want string) {
		t.Helper()
		for _, usage := range []any{SessionStats(s, &window)["contextUsage"], s.publishedSnapshot().contextUsage(&window)} {
			raw, err := json.Marshal(contextUsageWire(usage.(map[string]any)))
			if err != nil || string(raw) != want {
				t.Fatalf("context usage = %s, err = %v, want %s", raw, err, want)
			}
		}
	}
	check(`{"tokens":3,"contextWindow":100,"percent":3.0,"estimated":true}`)
	s.AppendMessage(json.RawMessage(`{"role":"user","content":"next"}`), "")
	check(`{"tokens":4,"contextWindow":100,"percent":4.0,"estimated":true}`)
	s.AppendMessage(json.RawMessage(`{"role":"assistant","content":[],"usage":{"input":12},"stopReason":"stop"}`), "")
	check(`{"tokens":12,"contextWindow":100,"percent":12.0}`)
}

func TestSessionStatsCountsAndContextUsage(t *testing.T) {
	home := t.TempDir()
	data := `{"type":"session","id":"stats-id","timestamp":"t","cwd":"/tmp"}
{"type":"message","id":"u","timestamp":"t","message":{"role":"user","content":"12345678"}}
{"type":"message","id":"a","parentId":"u","timestamp":"t","message":{"role":"assistant","content":[{"type":"toolCall","name":"x","arguments":{}}],"usage":{"input":20,"output":3,"cacheRead":5,"cacheWrite":2,"totalTokens":30,"cost":{"total":0.75}}}}
{"type":"message","id":"tr","parentId":"a","timestamp":"t","message":{"role":"toolResult","content":"ok"}}
`
	lines := strings.SplitN(strings.TrimSpace(data), "\n", 2)
	entries := ""
	if len(lines) == 2 {
		entries = lines[1]
	}
	var header struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &header); err != nil {
		t.Fatal(err)
	}
	path := seedTranscript(t, home, header.ID, lines[0], entries)
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	window := uint64(100)
	stats := SessionStats(store, &window)
	if stats["sessionId"] != "stats-id" || stats["userMessages"] != uint64(1) || stats["assistantMessages"] != uint64(1) || stats["toolCalls"] != uint64(1) || stats["toolResults"] != uint64(1) || stats["totalMessages"] != uint64(3) {
		t.Fatalf("stats = %#v", stats)
	}
	tokens := stats["tokens"].(map[string]uint64)
	if tokens["input"] != 20 || tokens["total"] != 30 || stats["cost"] != 0.75 {
		t.Fatalf("usage = %#v, cost=%v", tokens, stats["cost"])
	}
	context := stats["contextUsage"].(map[string]any)
	if context["tokens"] != uint64(31) || context["percent"] != 31.0 {
		t.Fatalf("context = %#v", context)
	}
}

func TestSessionStatsIncludesWindowedOlderPath(t *testing.T) {
	home := t.TempDir()
	data := `{"type":"session","id":"window-id","timestamp":"t","cwd":"/tmp"}` + "\n"
	lines := strings.SplitN(strings.TrimSpace(data), "\n", 2)
	entries := ""
	if len(lines) == 2 {
		entries = lines[1]
	}
	var header struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &header); err != nil {
		t.Fatal(err)
	}
	path := seedTranscript(t, home, header.ID, lines[0], entries)
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	older := core.WindowStats{TotalMessages: 4, UserMessages: 2, AssistantMessages: 1, ToolResults: 1, ToolCalls: 3, Input: 10, Output: 4, CacheRead: 2, CacheWrite: 1, Cost: 0.5}
	raw, err := json.Marshal(older)
	if err != nil {
		t.Fatal(err)
	}
	store.SetWindowView(SessionWindowView{OlderPathStats: raw})
	window := uint64(100)
	stats := SessionStats(store, &window)
	if stats["userMessages"] != uint64(2) || stats["assistantMessages"] != uint64(1) || stats["totalMessages"] != uint64(4) {
		t.Fatalf("window counts = %#v", stats)
	}
	tokens := stats["tokens"].(map[string]uint64)
	if tokens["input"] != 10 || tokens["output"] != 4 || tokens["total"] != 17 || stats["cost"] != 0.5 {
		t.Fatalf("window usage = %#v cost=%v", tokens, stats["cost"])
	}

	store.AppendEntry("compaction", map[string]json.RawMessage{"firstKeptEntryId": json.RawMessage(`"kept"`)}, "t")
	store.AppendEntry("message", map[string]json.RawMessage{"message": json.RawMessage(`{"role":"user","content":"kept"}`)}, "t")
	boundaryStats := SessionStats(store, &window)
	if boundaryStats["userMessages"] != uint64(1) || boundaryStats["totalMessages"] != uint64(1) {
		t.Fatalf("compaction counts = %#v", boundaryStats)
	}
	boundaryTokens := boundaryStats["tokens"].(map[string]uint64)
	if boundaryTokens["input"] != 10 || boundaryTokens["total"] != 17 || boundaryStats["cost"] != 0.5 {
		t.Fatalf("compaction usage = %#v cost=%v", boundaryTokens, boundaryStats["cost"])
	}
}

func TestSessionStatsSkipsZeroPostCompactionUsage(t *testing.T) {
	home := t.TempDir()
	path := seedTranscript(t, home, "zero-id", `{"type":"session","id":"zero-id","timestamp":"t","cwd":"/tmp"}`, "")
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	store.AppendEntry("compaction", map[string]json.RawMessage{}, "t")
	store.AppendMessage(json.RawMessage(`{"role":"assistant","stopReason":"end_turn","content":"","usage":{"input":12,"output":0,"totalTokens":12}}`), "t")
	message := json.RawMessage(`{"role":"assistant","stopReason":"end_turn","content":"","usage":{"input":0,"output":0,"totalTokens":0}}`)
	store.AppendMessage(message, "t")
	window := uint64(100)
	stats := SessionStats(store, &window)
	context := stats["contextUsage"].(map[string]any)
	if context["tokens"] != uint64(12) || context["percent"] != 12.0 {
		t.Fatalf("session context = %#v", context)
	}
	if context := ContextUsage(store.Branch(), &window); context["tokens"] != uint64(12) || context["percent"] != 12.0 {
		t.Fatalf("helper context = %#v", context)
	}
}

func TestSessionStatsContextUsesStrictBranchAcrossMissingParent(t *testing.T) {
	home := t.TempDir()
	data := `{"type":"session","id":"gap","timestamp":"t","cwd":"/tmp"}
{"type":"message","id":"old","timestamp":"t","message":{"role":"assistant","content":"","usage":{"input":80,"output":0,"totalTokens":80}}}
{"type":"message","id":"new","parentId":"missing","timestamp":"t","message":{"role":"user","content":"12345678"}}
`
	lines := strings.SplitN(strings.TrimSpace(data), "\n", 2)
	entries := ""
	if len(lines) == 2 {
		entries = lines[1]
	}
	var header struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &header); err != nil {
		t.Fatal(err)
	}
	path := seedTranscript(t, home, header.ID, lines[0], entries)
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	window := uint64(100)
	stats := SessionStats(store, &window)
	context := stats["contextUsage"].(map[string]any)
	if context["tokens"] != uint64(2) || context["percent"] != 2.0 {
		t.Fatalf("context = %#v", context)
	}
	if stats["totalMessages"] != uint64(2) {
		t.Fatalf("bridged message count = %v", stats["totalMessages"])
	}
}
