package daemon

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestAcpSessionInfoFiltersEmptyAndSubagentRows(t *testing.T) {
	if AcpSessionInfo(map[string]any{"rlmDepth": 1, "messageCount": 2}) != nil {
		t.Fatal("subagent listed")
	}
	if AcpSessionInfo(map[string]any{"messageCount": 0}) != nil {
		t.Fatal("empty listed")
	}
	row := AcpSessionInfo(map[string]any{"id": "s", "cwd": "/tmp", "firstMessage": "hello", "messageCount": 2})
	if row["title"] != "hello" {
		t.Fatalf("%v", row)
	}
}
func TestAcpHistoryReplayOrder(t *testing.T) {
	messages := []map[string]any{{"role": "user", "content": []any{map[string]any{"type": "text", "text": "x"}}}, {"role": "assistant", "content": []any{map[string]any{"type": "thinking", "thinking": "t"}, map[string]any{"type": "text", "text": "a"}, map[string]any{"type": "toolCall", "id": "c", "name": "bash", "arguments": map[string]any{}}}}, {"role": "toolResult", "toolCallId": "c"}}
	got := AcpHistoryUpdates(messages)
	if len(got) != 5 || got[0]["sessionUpdate"] != "user_message_chunk" || got[1]["sessionUpdate"] != "agent_thought_chunk" || got[2]["sessionUpdate"] != "agent_message_chunk" || got[3]["sessionUpdate"] != "tool_call" || got[4]["sessionUpdate"] != "tool_call_update" {
		t.Fatalf("%v", got)
	}
}

type listTestBackend struct{ page map[string]any }

func (b listTestBackend) ListSavedSessions(_ string, _ uint64, _ *string) (map[string]any, error) {
	return b.page, nil
}
func (b listTestBackend) OpenSavedSession(_, _ string, _ any) (AcpDaemonBinding, []map[string]any, error) {
	panic("unexpected session open")
}

func TestAcpSessionListCwdDoesNotCleanMissingPaths(t *testing.T) {
	base := t.TempDir()
	// Join cleans paths, so retain the missing component explicitly.
	cwd := filepath.Join(base, "missing") + "/../target"
	row := map[string]any{"id": "s", "cwd": filepath.Join(base, "target"), "messageCount": 1}
	sink := make(AcpFrameSink, 1)
	AcpHandleSessionList(1, map[string]any{"cwd": cwd}, &AcpDaemonState{}, listTestBackend{map[string]any{"sessions": []any{row}, "nextCursor": "next"}}, sink)
	frame := <-sink
	want := map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"sessions": []map[string]any{}, "nextCursor": "next"}}
	if !reflect.DeepEqual(frame, want) {
		t.Fatalf("got %#v, want %#v", frame, want)
	}
}
