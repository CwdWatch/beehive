package core

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestAppendChildUsageAttributionUpdatesTargetAfterAppendReallocation(t *testing.T) {
	assistant := types.FileEntry{
		Type: "message", ID: "assistant-1",
		Fields: types.OrderedObject{Values: map[string]json.RawMessage{
			"message": json.RawMessage(`{"role":"assistant","usage":{"input":1,"output":2}}`),
		}},
	}
	manager := &SessionManager{
		fileEntries: make([]types.FileEntry, 1, 1),
		byID:        map[string]int{"assistant-1": 0},
	}
	manager.fileEntries[0] = assistant
	want := types.Usage{Input: 12, Output: 7, TotalTokens: 19}
	if _, err := manager.AppendChildUsageAttribution("child-usage-1", "assistant-1", types.Usage{Input: 3}, want, nil); err != nil {
		t.Fatal(err)
	}
	var message types.OrderedObject
	if err := json.Unmarshal(manager.fileEntries[0].Fields.Values["message"], &message); err != nil {
		t.Fatal(err)
	}
	var got types.Usage
	if err := json.Unmarshal(message.Values["usage"], &got); err != nil {
		t.Fatal(err)
	}
	if got.Input != want.Input || got.Output != want.Output || got.TotalTokens != want.TotalTokens {
		t.Fatalf("assistant usage=%#v, want %#v", got, want)
	}
}

// Mirrors the synthetic compaction in Rust's append_compaction_serializes_the_full_ts_record,
// checking the entire durable row rather than only selected serialized fields.
func TestAppendCompactionPersistsRustRecord(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	manager := Persisted(dir, dir)
	parent, err := manager.AppendSessionInfo("synthetic")
	if err != nil {
		t.Fatal(err)
	}
	fromHook := false
	id, err := manager.AppendCompaction(types.CompactionEntry{
		Summary: "the overflow summary", FirstKeptEntryID: "e4", TokensBefore: 214,
		Details: json.RawMessage(`{"readFiles":[],"modifiedFiles":[]}`), FromHook: &fromHook,
		Usage: &types.Usage{Input: 20, Output: 10, CacheRead: 80, TotalTokens: 110},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.flushNow(); err != nil {
		t.Fatal(err)
	}
	store, err := DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	lines, _, err := store.Lines(context.Background(), manager.SessionID(), 0)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &got); err != nil {
		t.Fatal(err)
	}
	if got["id"] != id || got["parentId"] != parent || got["timestamp"] == "" || got["timestamp"] == nil {
		t.Fatalf("bad generated entry metadata: %#v", got)
	}
	delete(got, "id")
	delete(got, "parentId")
	delete(got, "timestamp")
	var want map[string]any
	if err := json.Unmarshal([]byte(`{"type":"compaction","summary":"the overflow summary","firstKeptEntryId":"e4","tokensBefore":214,"details":{"readFiles":[],"modifiedFiles":[]},"fromHook":false,"usage":{"input":20,"output":10,"cacheRead":80,"cacheWrite":0,"totalTokens":110,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}}}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("persisted row = %#v, want %#v", got, want)
	}
}
