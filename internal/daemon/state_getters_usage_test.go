package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestUsageReadersAgreeOnModelUsageRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.jsonl")
	const records = `{"type":"session","version":3,"id":"fixture","cwd":"/","timestamp":"t"}
{"type":"custom","id":"recorded","parentId":null,"timestamp":"t","customType":"model_usage","data":{"provider":"","modelId":"model","usage":{"input":9007199254740993,"output":7,"totalTokens":9007199254741000,"cost":{"total":0.5}}}}
{"type":"custom","id":"incomplete","parentId":"recorded","timestamp":"t","customType":"model_usage","data":{"usage":{"input":10,"output":5,"totalTokens":15}}}
{"type":"custom","id":"invalid","parentId":"incomplete","timestamp":"t","customType":"model_usage","data":{"provider":"fixture","modelId":"model","usage":{"input":11,"output":null,"totalTokens":11}}}
`
	if err := os.WriteFile(path, []byte(records), 0600); err != nil {
		t.Fatal(err)
	}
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
