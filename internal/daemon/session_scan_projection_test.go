package daemon

import "testing"

func TestSessionScanFirstMessageIgnoresNonTextBlocks(t *testing.T) {
	a := sessionInfoAccumulator{}
	line := []byte(`{"type":"message","id":"m","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":[{"type":"text","text":""},42,{"type":"text","text":false},{"type":"text","text":null},{"type":"image"},{"type":"text","text":"hello"}]}}`)
	if !foldSessionInfoLine(&a, line) {
		t.Fatal("scan failed")
	}
	if a.info.FirstMessage != " hello" || a.info.MessageCount != 1 {
		t.Fatalf("first message = %q, count = %d", a.info.FirstMessage, a.info.MessageCount)
	}
}
