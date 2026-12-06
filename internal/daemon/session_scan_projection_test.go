package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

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

func TestSessionScanTornTailActivitySetsModified(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	fixture := `{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/tmp"}` + "\n" +
		`{"type":"message","id":"m","timestamp":"2026-01-02T00:00:00.000Z","message":{"role":"user","content":"hello","timestamp":1767312000000}}`
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	info, ok := ReadSessionInfo(path)
	if !ok || info.Modified != "2026-01-02T00:00:00.000Z" || info.FirstMessage != "hello" || info.MessageCount != 1 {
		t.Fatalf("scan = %#v, ok = %v", info, ok)
	}
}

func TestSessionScanStateAcceptsEmptyString(t *testing.T) {
	a := sessionInfoAccumulator{}
	for _, line := range []string{
		`{"type":"session_state","id":"a","timestamp":"t","state":{"status":"hidden"}}`,
		`{"type":"session_state","id":"b","timestamp":"t","state":{"status":""}}`,
		`{"type":"session_state","id":"c","timestamp":"t","state":{"status":null}}`,
	} {
		if !foldSessionInfoLine(&a, []byte(line)) {
			t.Fatal("scan failed")
		}
	}
	if a.info.State == nil || *a.info.State != "" {
		t.Fatalf("state = %v, want empty string", a.info.State)
	}
}
