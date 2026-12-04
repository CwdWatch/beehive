package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSessionStatsCountsAndContextUsage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stats.jsonl")
	data := `{"type":"session","id":"stats-id","timestamp":"t","cwd":"/tmp"}
{"type":"message","id":"u","timestamp":"t","message":{"role":"user","content":"12345678"}}
{"type":"message","id":"a","parentId":"u","timestamp":"t","message":{"role":"assistant","content":[{"type":"toolCall","name":"x","arguments":{}}],"usage":{"input":20,"output":3,"cacheRead":5,"cacheWrite":2,"totalTokens":30,"cost":{"total":0.75}}}}
{"type":"message","id":"tr","parentId":"a","timestamp":"t","message":{"role":"toolResult","content":"ok"}}
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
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
	if context["tokens"] != uint64(30) || context["percent"] != 30.0 {
		t.Fatalf("context = %#v", context)
	}
}
