package core

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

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
