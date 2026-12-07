package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSessionInfoIgnoresUnrelatedCustomType(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := `{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" +
		`{"type":"message","id":"m","timestamp":"t","customType":42,"message":{"role":"user","timestamp":1,"content":"hello"}}` + "\n"
	if err := os.WriteFile(path, []byte(rows), 0600); err != nil {
		t.Fatal(err)
	}
	got, ok := ReadSessionInfo(path)
	if !ok || got.MessageCount != 1 || got.FirstMessage != "hello" || got.Modified != "1970-01-01T00:00:00.001Z" {
		t.Fatalf("info = %#v, ok = %v", got, ok)
	}
}

func TestSessionInfoRejectsInvalidUTF8(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := []byte(`{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n")
	rows = append(rows, []byte(`{"type":"session_info","id":"i","timestamp":"t","name":"`)...)
	rows = append(rows, 0xff)
	rows = append(rows, []byte("\"}\n")...)
	if err := os.WriteFile(path, rows, 0600); err != nil {
		t.Fatal(err)
	}
	if info, ok := ReadSessionInfo(path); ok {
		t.Fatalf("invalid UTF-8 accepted: %#v", info)
	}
}

// Rust's ScanUsage rejects a null token count and skips the whole message row.
func TestSessionInfoSkipsMessageWithNullUsageCount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := `{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" +
		`{"type":"message","id":"m","timestamp":"t","message":{"role":"assistant","provider":"p","model":"model","timestamp":1,"usage":{"input":null}}}` + "\n"
	if err := os.WriteFile(path, []byte(rows), 0600); err != nil {
		t.Fatal(err)
	}
	got, ok := ReadSessionInfo(path)
	if !ok || got.MessageCount != 0 || got.Model != nil || got.Modified != "2026-01-01T00:00:00.000Z" || got.Usage != nil {
		t.Fatalf("info = %#v, ok = %v", got, ok)
	}
}

func TestSessionInfoLatestHeaderClearsOmittedDepth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := `{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work","rlmDepth":3}` + "\n" +
		`{"type":"message","id":"m","timestamp":"t","message":{"role":"user","timestamp":1}}` + "\n" +
		`{"type":"session","id":"s","timestamp":"2026-01-02T00:00:00.000Z","cwd":"/work"}` + "\n"
	if err := os.WriteFile(path, []byte(rows), 0600); err != nil {
		t.Fatal(err)
	}
	got, ok := ReadSessionInfo(path)
	if !ok || got.RLMDepth != 0 {
		t.Fatalf("info = %#v, ok = %v", got, ok)
	}
}
