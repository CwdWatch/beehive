package daemon

import (
	"encoding/json"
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
	got := AcpHistoryUpdates(messages, &AcpWireMappingState{})
	if len(got) != 5 || got[0]["sessionUpdate"] != "user_message_chunk" || got[1]["sessionUpdate"] != "agent_thought_chunk" || got[2]["sessionUpdate"] != "agent_message_chunk" || got[3]["sessionUpdate"] != "tool_call" || got[4]["sessionUpdate"] != "tool_call_update" {
		t.Fatalf("%v", got)
	}
}

func TestAcpHistoryToolInputPreservesNullAndNonStringCode(t *testing.T) {
	messages := []map[string]any{{"role": "assistant", "content": []any{
		map[string]any{"type": "toolCall", "id": "a", "name": "bash"},
		map[string]any{"type": "toolCall", "id": "b", "name": "python_repl", "arguments": map[string]any{"code": 1, "other": true}},
	}}}
	got := AcpHistoryUpdates(messages, &AcpWireMappingState{})
	want := []map[string]any{
		{"sessionUpdate": "tool_call", "toolCallId": "a", "title": "bash", "kind": AcpToolExecute, "status": AcpToolInProgress, "rawInput": nil},
		{"sessionUpdate": "tool_call", "toolCallId": "b", "title": "Python cell", "kind": AcpToolExecute, "status": AcpToolInProgress, "rawInput": map[string]any{"code": 1, "other": true}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestAcpHistoryProjectionUsesLiveMapping(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": "hello"},
		{"role": "user", "content": []any{map[string]any{"type": "text", "text": "one"}, map[string]any{"type": "text", "text": "two"}}},
		{"role": "assistant", "content": []any{map[string]any{"type": "thinking", "thinking": "plan"}, map[string]any{"type": "text", "text": "running"}, map[string]any{"type": "toolCall", "id": "c", "name": "python_repl", "arguments": map[string]any{"code": "1/0", "hidden": true}}}},
		{"role": "toolResult", "toolCallId": "c", "content": []any{map[string]any{"type": "text", "text": "error"}}, "isError": true},
	}
	mapping := &AcpWireMappingState{}
	got := AcpHistoryUpdates(messages, mapping)
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	const want = `[{"content":{"type":"text","text":"hello"},"sessionUpdate":"user_message_chunk"},{"content":{"type":"text","text":"one two"},"sessionUpdate":"user_message_chunk"},{"content":{"type":"text","text":"plan"},"messageId":"beehive-assistant-1","sessionUpdate":"agent_thought_chunk"},{"content":{"type":"text","text":"running"},"messageId":"beehive-assistant-1","sessionUpdate":"agent_message_chunk"},{"kind":"execute","rawInput":{"code":"1/0"},"sessionUpdate":"tool_call","status":"in_progress","title":"Python cell","toolCallId":"c"},{"content":[{"type":"content","content":{"type":"text","text":"error"}}],"sessionUpdate":"tool_call_update","status":"failed","toolCallId":"c"}]`
	if string(encoded) != want {
		t.Fatalf("got %s, want %s", encoded, want)
	}
	next := AcpWireUpdates(map[string]any{"type": "message_update", "message": map[string]any{"role": "assistant"}, "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "next"}}, mapping)
	if next[0]["messageId"] != "beehive-assistant-2" {
		t.Fatalf("mapping was not retained: %#v", next)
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
