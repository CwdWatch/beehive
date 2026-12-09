package daemon

import (
	"bufio"
	"encoding/json"
	"net"
	"path/filepath"
	"sync"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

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

// After a restart a child could run while its parent was not loaded; the parent then vanished
// from the child's family and agent_message.send(receiver_role="parent") failed.
func TestFamilyKeepsParentThatIsNotRunning(t *testing.T) {
	socketPath := filepath.Join(t.TempDir(), "supervisor.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("{\"type\":\"daemon_hello\"}\n"))
		line, err := bufio.NewReader(conn).ReadBytes('\n')
		if err != nil {
			return
		}
		var envelope struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(line, &envelope)
		peers := []any{map[string]any{"activeSessionId": "sibling", "sessionId": "sibling-session", "sessionName": "sib", "rlmDepth": 1, "parentSessionId": "parent-session"}}
		response, _ := json.Marshal(map[string]any{"type": "response", "id": envelope.ID, "success": true, "data": map[string]any{"sessions": peers}})
		_, _ = conn.Write(append(response, '\n'))
	}()
	summary := map[string]any{"sessionId": "child-session", "rlmDepth": 1, "parentSessionId": "parent-session", "parentActiveSessionId": "gone"}
	controller := &LinkAgentMessageController{Link: NewSupervisorLink(socketPath), ActiveSessionID: "child", OwnSummary: &sync.Mutex{}, Summary: &summary}
	family, err := controller.Family()
	if err != nil {
		t.Fatal(err)
	}
	var parent *core.AgentFamilyMember
	for i := range family {
		if family[i].Relationship == core.AgentFamilyParent {
			parent = &family[i]
		}
	}
	if parent == nil || parent.ID != "parent-session" {
		t.Fatalf("parent missing from family: %#v", family)
	}
}

// A passive sibling is still addressable after its worker has stopped.
func TestFamilyIncludesPassiveSibling(t *testing.T) {
	socketPath := filepath.Join(t.TempDir(), "supervisor.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("{\"type\":\"daemon_hello\"}\n"))
		line, err := bufio.NewReader(conn).ReadBytes('\n')
		if err != nil {
			return
		}
		var envelope struct {
			ID      string         `json:"id"`
			Command map[string]any `json:"command"`
		}
		_ = json.Unmarshal(line, &envelope)
		data := map[string]any{"peers": []any{}}
		if envelope.Command["view"] == "family_roster" {
			data = map[string]any{"sessions": []any{map[string]any{"id": "sibling-session", "sessionId": "sibling-session", "sessionName": "sib", "rlmDepth": 1, "parentSessionId": "parent-session", "aliases": []any{"old-active"}}, map[string]any{"id": "child-active", "sessionId": "grandchild-session", "parentSessionId": "child-session", "rlmChildId": "kid-id"}}}
		}
		response, _ := json.Marshal(map[string]any{"type": "response", "id": envelope.ID, "success": true, "data": data})
		_, _ = conn.Write(append(response, '\n'))
	}()
	summary := map[string]any{"sessionId": "child-session", "rlmDepth": 1, "parentSessionId": "parent-session"}
	children := NewSupervisorChildSessions(nil, "", "", "")
	children.Register(ChildRecord{ChildID: "kid-id", ActiveSessionID: "child-active", SessionName: "kid"})
	controller := &LinkAgentMessageController{Link: NewSupervisorLink(socketPath), ActiveSessionID: "child", OwnSummary: &sync.Mutex{}, Summary: &summary, Children: children}
	family, err := controller.Family()
	if err != nil {
		t.Fatal(err)
	}
	var sibling, child bool
	for _, member := range family {
		if member.Relationship == core.AgentFamilySibling && member.MatchesSelector("sib") && member.MatchesSelector("old-active") {
			sibling = true
		}
		if member.Relationship == core.AgentFamilyChild && member.MatchesSelector("kid") {
			child = true
		}
	}
	if !sibling || !child {
		t.Fatalf("family member missing: %#v", family)
	}
}
