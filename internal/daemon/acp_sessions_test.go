package daemon

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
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
func TestAcpHistoryRejectsMalformedUserContent(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": []any{map[string]any{"type": "text", "text": "visible"}, map[string]any{"type": "image", "data": "bad"}}},
		{"role": "user", "content": []any{map[string]any{"type": "text", "text": "visible"}, map[string]any{"type": "text", "text": 1}}},
	}
	got := AcpHistoryUpdates(messages, &AcpWireMappingState{})
	if len(got) != 0 {
		t.Fatalf("malformed user content replayed: %#v", got)
	}
}

func TestAcpHistoryReplayOrder(t *testing.T) {
	messages := []map[string]any{{"role": "user", "content": []any{map[string]any{"type": "text", "text": "x"}}}, {"role": "assistant", "content": []any{map[string]any{"type": "thinking", "thinking": "t"}, map[string]any{"type": "text", "text": "a"}, map[string]any{"type": "toolCall", "id": "c", "name": "bash", "arguments": map[string]any{}}}}, {"role": "toolResult", "toolCallId": "c"}}
	got := AcpHistoryUpdates(messages, &AcpWireMappingState{})
	if len(got) != 5 || got[0]["sessionUpdate"] != "user_message_chunk" || got[1]["sessionUpdate"] != "agent_thought_chunk" || got[2]["sessionUpdate"] != "agent_message_chunk" || got[3]["sessionUpdate"] != "tool_call" || got[4]["sessionUpdate"] != "tool_call_update" {
		t.Fatalf("%v", got)
	}
}

func TestAcpHistoryCompletedToolTurn(t *testing.T) {
	messages := []map[string]any{
		{"role": "assistant", "content": []any{map[string]any{"type": "toolCall", "id": "call-1", "name": "python_repl", "arguments": map[string]any{"code": "1+1"}}}},
		{"role": "toolResult", "toolCallId": "call-1", "toolName": "python_repl", "content": []any{map[string]any{"type": "text", "text": "2"}}, "isError": false},
	}
	got := AcpHistoryUpdates(messages, &AcpWireMappingState{})
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	const want = `[{"kind":"execute","rawInput":{"code":"1+1"},"sessionUpdate":"tool_call","status":"in_progress","title":"Python cell","toolCallId":"call-1"},{"content":[{"type":"content","content":{"type":"text","text":"2"}}],"sessionUpdate":"tool_call_update","status":"completed","toolCallId":"call-1"}]`
	if string(encoded) != want {
		t.Fatalf("got %s, want %s", encoded, want)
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
func (b listTestBackend) OpenSavedSession(_ map[string]any, _ any) (AcpDaemonBinding, []map[string]any, error) {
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
	next := any("next")
	want := map[string]any{"jsonrpc": "2.0", "id": 1, "result": acpListResult{Sessions: []acpListSession{}, NextCursor: &next}}
	if !reflect.DeepEqual(frame, want) {
		t.Fatalf("got %#v, want %#v", frame, want)
	}
}

type loadStateFailureBackend struct{ inheritedPauseFixture }

func (*loadStateFailureBackend) ConnectionState(string) (map[string]any, error) {
	return nil, errors.New("state unavailable")
}

func TestAcpEmptyLoadWithUnavailableStateReturnsEmptyConfigOptions(t *testing.T) {
	binding := AcpDaemonBinding{SessionID: "saved", ActiveSessionID: "active"}
	state := NewAcpDaemonState(binding)
	sink := make(AcpFrameSink, 1)
	if !AcpAdmitSession(1, nil, binding, nil, true, state, &loadStateFailureBackend{}, sink) {
		t.Fatal("empty load admission failed")
	}
	frame, err := json.Marshal(<-sink)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"id":1,"jsonrpc":"2.0","result":{"configOptions":[]}}`
	if string(frame) != want {
		t.Fatalf("got %s, want %s", frame, want)
	}
}

func TestAcpLoadUsesSelectedCatalogRow(t *testing.T) {
	client, server := net.Pipe()
	link := newAttachedDaemonLink(client)
	defer link.Close()
	defer server.Close()
	done := make(chan int, 1)
	go func() {
		scanner := bufio.NewScanner(server)
		encoder := json.NewEncoder(server)
		lists := 0
		for scanner.Scan() {
			var req map[string]any
			if json.Unmarshal(scanner.Bytes(), &req) != nil {
				break
			}
			cmd := req["command"].(map[string]any)
			var data any
			success := true
			switch cmd["type"] {
			case "list_saved_sessions":
				lists++
				if lists > 1 {
					success = false
				} else {
					data = map[string]any{"sessions": []any{map[string]any{"id": "s", "cwd": "/work", "path": "/saved"}}}
				}
			case "create":
				data = map[string]any{"activeSessionId": "old"}
			case "get_messages":
				data = map[string]any{"messages": []any{}}
			}
			if encoder.Encode(map[string]any{"type": "response", "id": req["id"], "success": success, "data": data}) != nil {
				break
			}
			if cmd["type"] == "get_messages" || !success {
				break
			}
		}
		done <- lists
	}()
	state := NewAcpDaemonState(AcpDaemonBinding{ActiveSessionID: "old"})
	backend := &attachedAcpBackend{link: link, state: state, options: DaemonAcpOptions{CreateCommand: map[string]any{"type": "create"}}}
	sink := make(AcpFrameSink, 1)
	_, _, ok := AcpHandleSessionLoad(1, map[string]any{"sessionId": "s"}, state, backend, sink)
	lists := <-done
	if !ok || lists != 1 {
		t.Fatalf("load success=%v, catalog reads=%d", ok, lists)
	}
}
