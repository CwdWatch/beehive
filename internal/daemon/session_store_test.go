package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSessionHeaderBoundedAndEntryLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	data := "{\"type\":\"session\",\"id\":\"abc\",\"timestamp\":\"2026-01-01T00:00:00.000Z\",\"cwd\":\"/tmp\"}\n" + "{\"type\":\"message\",\"id\":\"row1\",\"timestamp\":\"x\",\"message\":{\"role\":\"user\",\"content\":\"hello\"}}\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	h, ok := ReadSessionHeaderBounded(path)
	if !ok || h.ID != "abc" {
		t.Fatalf("header = %#v, %v", h, ok)
	}
	s, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Entries) != 1 || s.LeafID != "row1" {
		t.Fatalf("entries = %#v, leaf=%q", s.Entries, s.LeafID)
	}
}

func TestSessionHeaderBoundedRejectsOverlongFirstLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, append([]byte("{\"type\":\"session\",\"id\":\"abc\",\"timestamp\":\"t\",\"cwd\":\""), append(make([]byte, 520), '\n')...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadSessionHeaderBounded(path); ok {
		t.Fatal("accepted overlong header")
	}
}

func TestReadSessionInfoScansMessagesAndSessionMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "info.jsonl")
	data := "{\"type\":\"session\",\"id\":\"id1\",\"timestamp\":\"2026-01-01T00:00:00.000Z\",\"cwd\":\"/work\"}\n" +
		"{\"type\":\"session_info\",\"name\":\" title \"}\n" +
		"{\"type\":\"message\",\"id\":\"m1\",\"timestamp\":\"t\",\"message\":{\"role\":\"user\",\"content\":\"hello\"}}\n" +
		"{\"type\":\"message\",\"id\":\"m2\",\"timestamp\":\"t\",\"message\":{\"role\":\"assistant\",\"provider\":\"openai\",\"model\":\"gpt-x\",\"timestamp\":1767225600000,\"content\":\"hi\"}}\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	info, ok := ReadSessionInfo(path)
	if !ok {
		t.Fatal("session info unavailable")
	}
	if info.MessageCount != 2 || info.FirstMessage != "hello" || info.Cwd != "/work" || info.Model == nil || (*info.Model)[1] != "gpt-x" {
		t.Fatalf("unexpected session info: %#v", info)
	}
}
