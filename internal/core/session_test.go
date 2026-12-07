package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestBuildSessionContextAssistantModelUsesExactFieldNames(t *testing.T) {
	const fixture = `{"type":"session","id":"s","version":3,"cwd":"/tmp","timestamp":"2026-01-01T00:00:00Z"}
{"type":"message","id":"a","parentId":null,"message":{"role":"assistant","content":[],"api":"anthropic-messages","provider":"real-provider","Provider":"wrong-provider","model":"real-model","Model":"wrong-model","usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},"stopReason":"stop","timestamp":0}}
`
	entries := ParseSessionEntries(fixture)
	if len(entries) != 2 || entries[1].Unknown {
		t.Fatalf("invalid fixture: %+v", entries)
	}
	want := &[2]string{"real-provider", "real-model"}
	if got := BuildSessionContext(entries, nil).Model; !reflect.DeepEqual(got, want) {
		t.Errorf("full context model = %v, want %v", got, want)
	}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	for _, cached := range []bool{false, true} {
		window, err := openWindow(path)
		if err != nil || window == nil {
			t.Fatalf("cached=%v: window=%v err=%v", cached, window, err)
		}
		if window.ReadStats().CacheHit != cached {
			t.Fatalf("cached=%v: cache hit=%v", cached, window.ReadStats().CacheHit)
		}
		if got := window.Context().Model; !reflect.DeepEqual(got, want) {
			t.Errorf("cached=%v: model = %v, want %v", cached, got, want)
		}
	}
}

func TestBuildSessionContextKeepsAncestryThroughMalformedCompaction(t *testing.T) {
	entries := ParseSessionEntries(`{"type":"message","id":"a","parentId":null,"message":{"role":"user","content":"before","timestamp":1}}
{"type":"compaction","id":"b","parentId":"a","summary":"malformed","firstKeptEntryId":""}
{"type":"message","id":"c","parentId":"b","message":{"role":"user","content":"after","timestamp":2}}`)
	if len(entries) != 3 || !entries[1].Unknown {
		t.Fatalf("expected the malformed row to survive parsing as Unknown: %+v", entries)
	}
	got, err := json.Marshal(BuildSessionContext(entries, nil).Messages)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"role":"user","content":"before","timestamp":1},{"role":"user","content":"after","timestamp":2}]`
	if string(got) != want {
		t.Fatalf("messages = %s, want %s", got, want)
	}
}

func TestBuildSessionContextOmitsFingerprintWithoutDigest(t *testing.T) {
	entries := ParseSessionEntries(`{"type":"compaction","id":"c","parentId":null,"timestamp":"2024-01-01T00:00:00Z","summary":"Résumé","firstKeptEntryId":"","tokensBefore":42,"harnessStateFingerprint":"orphan"}`)
	context := BuildSessionContext(entries, nil)
	got, err := json.Marshal(context.Messages)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"role":"compactionSummary","summary":"Résumé","tokensBefore":42,"retainedMessageCount":0,"timestamp":1704067200000}]`
	if string(got) != want {
		t.Fatalf("messages = %s, want %s", got, want)
	}
}

func TestBuildSessionContextKeepsNewestKernelNotice(t *testing.T) {
	oldID, newID := "old-kernel", "new-kernel"
	entry := func(id, content string, parent *string) types.FileEntry {
		return types.FileEntry{
			Type: "custom_message", ID: id, ParentID: parent,
			Fields: types.OrderedObject{Values: map[string]json.RawMessage{
				"customType": json.RawMessage(`"` + IPYTHON_STATE_CUSTOM_TYPE + `"`),
				"content":    json.RawMessage(`"` + content + `"`),
				"display":    json.RawMessage(`false`),
			}},
		}
	}
	context := buildSessionContext([]types.FileEntry{
		entry(oldID, "old namespace", nil),
		entry(newID, "new namespace", &oldID),
	}, nil)
	if len(context.Messages) != 1 {
		t.Fatalf("messages=%d, want only newest kernel notice", len(context.Messages))
	}
	var message types.OrderedObject
	if err := json.Unmarshal(context.Messages[0].Raw, &message); err != nil {
		t.Fatal(err)
	}
	var content string
	if err := json.Unmarshal(message.Values["content"], &content); err != nil {
		t.Fatal(err)
	}
	if content != "new namespace" {
		t.Fatalf("kernel notice content=%q, want newest namespace", content)
	}
}
