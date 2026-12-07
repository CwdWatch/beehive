package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestUsageScanDeduplicatesFirstAttribution(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	data := `{"type":"message","id":"parent","message":{"role":"assistant","usage":{"input":10}}}
{"type":"child_usage_attributed","id":"settlement","targetId":"parent","childUsage":{"input":2},"aggregateUsage":{"input":12}}
{"type":"child_usage_attributed","id":"settlement","targetId":"parent","childUsage":{"input":2},"aggregateUsage":{"input":12}}
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	scan, err := scanFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := scan.totals()
	want := SessionUsageTotals{Own: Usage{Input: 10}, Total: Usage{Input: 12}}
	if got != want {
		t.Fatalf("totals = %+v, want %+v", got, want)
	}
}

func TestUsageScanRejectsMalformedAssistantUsage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	data := `{"type":"message","id":"parent","message":{"role":"assistant","usage":{"input":10,"cacheRead":3}}}
{"type":"message","id":"parent","message":{"role":"assistant","usage":{"input":null}}}
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	scan, err := scanFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := SessionUsageTotals{Own: Usage{Input: 10, CacheRead: 3}, Total: Usage{Input: 10, CacheRead: 3}}
	if got := scan.totals(); got != want {
		t.Fatalf("totals = %+v, want %+v", got, want)
	}
}

func TestSessionUsageSummaryCostBreakdownWire(t *testing.T) {
	got, err := json.Marshal(SessionUsageSummary{InputTokens: 1, Cost: 1e-6, CostBreakdown: &UsageCost{Input: 1e-6, Output: 1e16, CacheRead: 1, CacheWrite: 0, Total: 1e-6}})
	want := `{"inputTokens":1,"outputTokens":0,"cost":1e-6,"costBreakdown":{"input":1e-6,"output":1e+16,"cacheRead":1,"cacheWrite":0,"total":1e-6}}`
	if err != nil || string(got) != want {
		t.Fatalf("got %s, %v; want %s", got, err, want)
	}
}

func TestSessionUsageSummaryCostJSON(t *testing.T) {
	for _, tc := range []struct {
		cost float64
		want string
	}{
		{0, `{"inputTokens":1,"outputTokens":0,"cost":0.0}`},
		{1e-6, `{"inputTokens":1,"outputTokens":0,"cost":1e-6}`},
		{1e16, `{"inputTokens":1,"outputTokens":0,"cost":1e+16}`},
	} {
		got, err := json.Marshal(SessionUsageSummary{InputTokens: 1, Cost: tc.cost})
		if err != nil || string(got) != tc.want {
			t.Errorf("cost %g: got %s, %v; want %s", tc.cost, got, err, tc.want)
		}
	}
}
