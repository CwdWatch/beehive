package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Match the Rust windowed-context parity fixture, including an off-path compaction.
func TestWindowedContextByteIdenticalToColdParse(t *testing.T) {
	var body strings.Builder
	body.WriteString(`{"type":"session","id":"s","version":3,"cwd":"/tmp","timestamp":"2026-01-01T00:00:00Z"}` + "\n")
	body.WriteString(`{"type":"thinking_level_change","id":"settings","parentId":null,"thinkingLevel":"high"}` + "\n")
	parent := "settings"
	for i := 0; i < 220; i++ {
		id := fmt.Sprintf("u%d", i)
		content := fmt.Sprintf("hello %d", i)
		if i == 0 {
			content = strings.Repeat("x", 200000)
		}
		row, err := json.Marshal(map[string]any{"type": "message", "id": id, "parentId": parent, "message": map[string]any{"role": "user", "content": content, "timestamp": 0}})
		if err != nil {
			t.Fatal(err)
		}
		body.Write(row)
		body.WriteByte('\n')
		parent = id
	}
	body.WriteString(fmt.Sprintf(`{"type":"compaction","id":"compact","parentId":%q,"summary":"summary","firstKeptEntryId":"u210","tokensBefore":999}`+"\n", parent))
	body.WriteString(`{"type":"compaction","id":"sibling","parentId":"u0","summary":"wrong","firstKeptEntryId":"u0","tokensBefore":999}` + "\n")
	body.WriteString(`{"type":"session_work_clock","id":"clock","parentId":"compact","activeMsSinceCompaction":2400,"compactionEpoch":"1"}` + "\n")
	body.WriteString(`{"type":"message","id":"leaf","parentId":"clock","message":{"role":"user","content":"latest","timestamp":0}}` + "\n")
	body.WriteString(`{"type":"model_change","id":"model","parentId":"leaf","provider":"openai","modelId":"gpt-5"}` + "\n")
	body.WriteString(`{"type":"message","id":"leaf2","parentId":"model","message":{"role":"user","content":"after the switch","timestamp":0}}` + "\n")
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(body.String()), 0600); err != nil {
		t.Fatal(err)
	}
	reference := buildSessionContext(parseSessionEntries(body.String()), nil)
	encode := func(context SessionContext) []byte {
		t.Helper()
		data, err := json.Marshal([]any{context.Messages, context.ThinkingLevel, context.ServiceTier, context.Model})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	want := encode(reference)
	for _, phase := range []struct {
		name     string
		cacheHit bool
	}{{"cold", false}, {"warm", true}} {
		window, err := openWindow(path)
		if err != nil {
			t.Fatal(err)
		}
		if window == nil {
			t.Fatalf("%s: window unavailable", phase.name)
		}
		if window.ReadStats().CacheHit != phase.cacheHit {
			t.Fatalf("%s: cache hit = %v", phase.name, window.ReadStats().CacheHit)
		}
		got := encode(window.Context())
		if !bytes.Equal(got, want) {
			t.Errorf("%s: context mismatch\ngot: %s\nwant: %s", phase.name, got, want)
		}
	}
	clock := []byte(`{"type":"session_work_clock","id":"latest-clock","parentId":"leaf2","activeMsSinceCompaction":2500}` + "\n")
	if err := AppendCached(path, clock, SessionLeaseHeld); err != nil {
		t.Fatal(err)
	}
	window, err := openWindow(path)
	if err != nil {
		t.Fatal(err)
	}
	if window == nil || !window.ReadStats().CacheHit || window.LeafID() != "latest-clock" {
		t.Fatalf("appended clock invalidated the window snapshot: %+v", window)
	}
	if got := encode(window.Context()); !bytes.Equal(got, want) {
		t.Errorf("appended clock changed context\ngot: %s\nwant: %s", got, want)
	}
}

func TestWindowSnapshotRejectsDuplicateRetainedID(t *testing.T) {
	body := `{"type":"session","id":"s","version":3,"cwd":"/tmp","timestamp":"2026-01-01T00:00:00Z"}` + "\n" +
		`{"type":"thinking_level_change","id":"settings","parentId":null,"thinkingLevel":"high"}` + "\n" +
		`{"type":"message","id":"leaf","parentId":"settings","message":{"role":"user","content":"hi","timestamp":0}}` + "\n"
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	window, err := openWindow(path)
	if err != nil || window == nil {
		t.Fatalf("initial window: %v, %v", window, err)
	}
	appendRow := `{"type":"message","id":"settings","parentId":"leaf","message":{"role":"user","content":"duplicate","timestamp":0}}` + "\n"
	if err := AppendCached(path, []byte(appendRow), SessionLeaseHeld); err != nil {
		t.Fatal(err)
	}
	window, err = openWindow(path)
	if err != nil {
		t.Fatal(err)
	}
	if window != nil {
		t.Fatalf("duplicate IDs must fall back to full replay; got context %+v", window.Context())
	}
}
