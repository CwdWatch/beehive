package daemon

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func seedUsageTranscript(t *testing.T, home, id, records string) {
	t.Helper()
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(records), "\n")
	if err := store.Create(context.Background(), id, lines[0]); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(context.Background(), id, lines[1:]...); err != nil {
		t.Fatal(err)
	}
}

func TestUsageReadersAgreeOnModelUsageRows(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	path := "fixture"
	const records = `{"type":"session","version":3,"id":"fixture","cwd":"/","timestamp":"t"}
{"type":"custom","id":"recorded","parentId":null,"timestamp":"t","customType":"model_usage","data":{"provider":"","modelId":"model","usage":{"input":9007199254740993,"output":7,"totalTokens":9007199254741000,"cost":{"total":0.5}}}}
{"type":"custom","id":"incomplete","parentId":"recorded","timestamp":"t","customType":"model_usage","data":{"usage":{"input":10,"output":5,"totalTokens":15}}}
{"type":"custom","id":"invalid","parentId":"incomplete","timestamp":"t","customType":"model_usage","data":{"provider":"fixture","modelId":"model","usage":{"input":11,"output":null,"totalTokens":11}}}
`
	seedUsageTranscript(t, home, path, records)
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	entries := runtimeEntries(store.Entries)
	want := Usage{Input: 9007199254740993, Output: 7, TotalTokens: 9007199254741000, Cost: UsageCost{Total: 0.5}}
	own, total := ComputeOwnAndTotalUsage(entries, entries)
	if own != want || total != want {
		t.Errorf("live usage = (%+v, %+v), want %+v", own, total, want)
	}
	if disk := readSessionUsage(path); disk == nil || disk.Own != want || disk.Total != want {
		t.Errorf("disk usage = %+v, want %+v", disk, want)
	}
	info, ok := ReadSessionInfo(path)
	if !ok || !reflect.DeepEqual(info.Usage, SessionUsageSummaryFrom(want)) {
		t.Errorf("session info usage = %+v, want %+v", info.Usage, SessionUsageSummaryFrom(want))
	}
}

func TestSavedModelUsageBridgesMissingParent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	path := "fixture"
	const records = `{"type":"session","version":3,"id":"fixture","cwd":"/","timestamp":"t"}
{"type":"custom","id":"before","parentId":null,"timestamp":"t","customType":"model_usage","data":{"provider":"faux","modelId":"one","usage":{"input":3,"output":4,"totalTokens":7,"cost":{"total":0.5}}}}
{"type":"custom","id":"after","parentId":"missing","timestamp":"t","customType":"model_usage","data":{"provider":"faux","modelId":"one","usage":{"input":5,"output":6,"totalTokens":11,"cost":{"total":0.25}}}}
`
	seedUsageTranscript(t, home, path, records)
	totals := readSessionUsage(path)
	if totals == nil {
		t.Fatal("could not read saved usage")
	}
	summary := SessionUsageSummaryFrom(totals.Own)
	if summary == nil {
		t.Fatal("no saved usage")
	}
	want := []ModelUsageSummary{{Provider: "faux", ID: "one", Input: 8, Output: 10, Cost: 0.75}}
	if got, ok := OwnUsageByModelOf(path, *summary); !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("saved model usage = %+v (%t), want %+v", got, ok, want)
	}
}

func TestWorkerTypedReplyPreservesUsageIntegers(t *testing.T) {
	const data = `{"tokens":{"input":9007199254740993,"total":9007199254741000}}`
	reply := WorkerReply{Relayed: &WorkerRelay{Payload: []byte(`{"type":"response","command":"get_session_stats","success":true,"data":` + data + `}`)}}
	response, err := reply.TypedResponse()
	if err != nil {
		t.Fatal(err)
	}
	if response.Type != "get_session_stats" {
		t.Fatalf("decoded command = %q", response.Type)
	}
	encoded, err := json.Marshal(response.Data)
	if err != nil || string(encoded) != data {
		t.Fatalf("data = %s (%v), want %s", encoded, err, data)
	}
}

func TestUsageFoldAttributionsAcrossModels(t *testing.T) {
	branch := []SessionEntry{
		{Type: "message", ID: "a", Fields: map[string]any{"message": map[string]any{"role": "assistant", "provider": "p", "model": "one", "usage": map[string]any{"input": 10, "totalTokens": 10}}}},
		{Type: "message", ID: "b", Fields: map[string]any{"message": map[string]any{"role": "assistant", "provider": "p", "model": "two", "usage": map[string]any{"input": 20, "totalTokens": 20}}}},
	}
	all := append([]SessionEntry{}, branch...)
	all = append(all,
		SessionEntry{Type: "child_usage_attributed", ID: "x", Fields: map[string]any{"targetId": "a", "childUsage": map[string]any{"input": 2, "totalTokens": 2}}},
		SessionEntry{Type: "child_usage_attributed", ID: "x", Fields: map[string]any{"targetId": "b", "childUsage": map[string]any{"input": 8, "totalTokens": 8}}},
		SessionEntry{Type: "child_usage_attributed", ID: "y", Fields: map[string]any{"targetId": "b", "childUsage": map[string]any{"input": 3, "totalTokens": 3}}},
	)
	own, total := ComputeOwnAndTotalUsage(branch, all)
	if own != (Usage{Input: 25, TotalTokens: 25}) || total != (Usage{Input: 30, TotalTokens: 30}) {
		t.Fatalf("own=%+v total=%+v", own, total)
	}
	want := []usageModelBucket{{Provider: "p", ID: "one", OwnUsage: Usage{Input: 8, TotalTokens: 8}}, {Provider: "p", ID: "two", OwnUsage: Usage{Input: 17, TotalTokens: 17}}}
	if got := ComputeOwnUsageByModel(branch, all, own, nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("buckets=%+v want %+v", got, want)
	}
}

func TestSharedUsageFoldIncludesCompaction(t *testing.T) {
	branch := []SessionEntry{
		{Type: "model_change", Fields: map[string]any{"provider": "p", "modelId": "m"}},
		{Type: "compaction", Fields: map[string]any{"usage": map[string]any{"input": 17, "output": 3, "totalTokens": 20, "cost": map[string]any{"total": 0.25}}}},
	}
	own, total := ComputeOwnAndTotalUsage(branch, branch)
	want := Usage{Input: 17, Output: 3, TotalTokens: 20, Cost: UsageCost{Total: 0.25}}
	if own != want || total != want {
		t.Fatalf("own=%+v total=%+v, want %+v", own, total, want)
	}
	buckets := ComputeOwnUsageByModel(branch, branch, own, nil)
	expected := []usageModelBucket{{Provider: "p", ID: "m", OwnUsage: want}}
	if !reflect.DeepEqual(buckets, expected) {
		t.Fatalf("buckets=%+v, want %+v", buckets, expected)
	}
}
