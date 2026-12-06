package daemon

import (
	"reflect"
	"testing"
)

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
