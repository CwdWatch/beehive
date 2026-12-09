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

func observeFixture(t *testing.T, roster, messages any) *LinkAgentObserveController {
	t.Helper()
	path := filepath.Join(t.TempDir(), "supervisor.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = conn.Write([]byte("{\"type\":\"daemon_hello\"}\n"))
				line, err := bufio.NewReader(conn).ReadBytes('\n')
				if err != nil {
					return
				}
				var request struct {
					ID      string         `json:"id"`
					Command map[string]any `json:"command"`
				}
				if json.Unmarshal(line, &request) != nil {
					return
				}
				data := messages
				if request.Command["type"] == "list_agent_peers" {
					data = roster
				}
				response, _ := json.Marshal(map[string]any{"type": "response", "id": request.ID, "success": true, "data": data})
				_, _ = conn.Write(append(response, '\n'))
			}()
		}
	}()
	summary := map[string]any{"id": "parent-active", "activeSessionId": "parent-active", "sessionId": "parent-session"}
	return NewLinkAgentObserveController(NewSupervisorLink(path), "parent-active", "", &sync.Mutex{}, &summary, nil, nil)
}

func TestObserveRejectsMissingRoster(t *testing.T) {
	for _, roster := range []map[string]any{{}, {"sessions": []any{"not a session"}}} {
		controller := observeFixture(t, roster, nil)
		if _, err := controller.ListAgents(core.AgentListNuclearFamily); err == nil {
			t.Errorf("invalid roster silently accepted: %#v", roster)
		}
	}
}

func TestObserveRecentMessagesIncludesToolNames(t *testing.T) {
	roster := map[string]any{"sessions": []any{map[string]any{"id": "child", "activeSessionId": "child", "sessionId": "child-session", "parentSessionId": "parent-session"}}}
	messages := map[string]any{"total": 1, "messages": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "toolCall", "id": "call", "name": "python_repl", "arguments": map[string]any{"code": "secret"}}}}}}}
	controller := observeFixture(t, roster, messages)
	got, err := controller.RecentMessages("child", 1, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 1 || len(got.Messages[0].ToolCalls) != 1 || got.Messages[0].ToolCalls[0] != "python_repl" {
		t.Fatalf("tool name missing: %#v", got.Messages)
	}
}

func TestFamilyRejectsMalformedRosterRows(t *testing.T) {
	observer := observeFixture(t, map[string]any{"sessions": []any{"not a session"}}, nil)
	controller := &LinkAgentMessageController{Link: observer.Link, ActiveSessionID: observer.ActiveSessionID, Summary: observer.OwnSummary, OwnSummary: observer.SummaryMu}
	if _, err := controller.Family(); err == nil {
		t.Fatal("malformed family row silently accepted")
	}
}
