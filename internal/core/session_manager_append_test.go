package core

import (
	"encoding/json"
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
