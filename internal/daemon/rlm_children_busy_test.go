package daemon

import "testing"

// A child working on a parent's follow-up message after its first run settled must hold the
// parent's goal; otherwise the parent mints a goal turn every few seconds while it waits.
func TestChildrenBusyCountsOnlyWorkingDirectChildren(t *testing.T) {
	records := []ChildRecord{{ChildID: "sub-1", ActiveSessionID: "active-1"}}
	for _, tc := range []struct {
		name  string
		peers []map[string]any
		want  bool
	}{
		{"streaming child", []map[string]any{{"activeSessionId": "active-1", "isStreaming": true}}, true},
		{"shell after turn", []map[string]any{{"activeSessionId": "active-1", "isStreaming": false, "hasBackgroundBash": true}}, true},
		{"shell by child id", []map[string]any{{"rlmChildId": "sub-1", "hasBackgroundBash": true}}, true},
		{"stranger shell", []map[string]any{{"activeSessionId": "other", "hasBackgroundBash": true}}, false},
		{"idle child", []map[string]any{{"activeSessionId": "active-1", "isStreaming": false}}, false},
		{"streaming stranger", []map[string]any{{"activeSessionId": "other", "isStreaming": true}}, false},
	} {
		if got := childrenBusy(records, tc.peers); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestChildBusyFlagsWaitForBackgroundBash(t *testing.T) {
	state := map[string]any{"isStreaming": false, "hasBackgroundBash": true}
	if !childBusyFlags(state) {
		t.Fatal("child settled before its shell finished")
	}
	state["hasBackgroundBash"] = false
	if childBusyFlags(state) {
		t.Fatal("idle child still busy after shell finished")
	}
}
