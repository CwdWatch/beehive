package daemon

import (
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
