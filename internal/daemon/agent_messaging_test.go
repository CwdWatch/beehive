package daemon

import "testing"

func TestFamilyIdentityRelationshipsUseDurableEdges(t *testing.T) {
	id := FamilyIdentity{ActiveSessionID: "active-child", SessionID: "child", SessionFile: "/sessions/11111111-1111-1111-1111-111111111111.jsonl", ParentActiveSessionID: "parent-active", ParentSessionID: "parent", ParentSessionPath: "/sessions/22222222-2222-2222-2222-222222222222.jsonl", RLMDepth: 1}
	cases := []struct {
		name string
		row  map[string]any
		want string
	}{{"parent", map[string]any{"activeSessionId": "parent-active", "sessionId": "parent"}, "parent"}, {"child", map[string]any{"activeSessionId": "grandchild", "parentSessionId": "child"}, "child"}, {"sibling", map[string]any{"activeSessionId": "sibling", "parentSessionId": "parent", "rlmDepth": float64(1)}, "sibling"}, {"depth mismatch", map[string]any{"parentSessionPath": "/sessions/11111111-1111-1111-1111-111111111111.jsonl", "rlmDepth": float64(1)}, ""}}
	for _, tc := range cases {
		if got := id.relationshipToRow(tc.row); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}
func TestRootFamilySiblingsExcludeSubagentRuntime(t *testing.T) {
	root := FamilyIdentity{ActiveSessionID: "root"}
	if got := root.relationshipToRow(map[string]any{"id": "other", "runtimeKind": "subagent"}); got != "" {
		t.Fatalf("subagent treated as root sibling: %q", got)
	}
	if got := root.relationshipToRow(map[string]any{"id": "other"}); got != "sibling" {
		t.Fatalf("parentless root not sibling: %q", got)
	}
}
