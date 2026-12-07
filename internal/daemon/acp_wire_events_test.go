package daemon

import (
	"encoding/json"
	"testing"
)

func TestAcpWireUpdatesCorrelateMessagesAndTools(t *testing.T) {
	s := AcpWireMappingState{}
	AcpWireUpdates(map[string]any{"type": "message_start", "message": map[string]any{"role": "assistant"}}, &s)
	updates := AcpWireUpdates(map[string]any{"type": "message_update", "message": map[string]any{"role": "assistant"}, "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "hi"}}, &s)
	if len(updates) != 1 || updates[0]["messageId"] != "beehive-assistant-1" {
		t.Fatalf("%v", updates)
	}
	tool := AcpWireUpdates(map[string]any{"type": "tool_execution_start", "toolCallId": "c", "toolName": "bash", "args": map[string]any{"command": "ls"}}, &s)
	if tool[0]["kind"] != AcpToolExecute {
		t.Fatalf("%v", tool)
	}
}
func TestAcpParsePromptBlocksPreservesEmptyResourceText(t *testing.T) {
	text, images, err := AcpParsePromptBlocks([]any{map[string]any{
		"type":     "resource",
		"resource": map[string]any{"uri": "file:///empty", "text": ""},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if text != "file:///empty\n" || len(images) != 0 {
		t.Fatalf("text = %q, images = %#v", text, images)
	}
}

func TestAcpWireUpdatesReserveMessageIDForNonTextDeltas(t *testing.T) {
	s := AcpWireMappingState{}
	AcpWireUpdates(map[string]any{"type": "message_update", "message": map[string]any{"role": "assistant"}, "assistantMessageEvent": map[string]any{"type": "toolcall_delta", "delta": "x"}}, &s)
	AcpWireUpdates(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant"}}, &s)
	updates := AcpWireUpdates(map[string]any{"type": "message_update", "message": map[string]any{"role": "assistant"}, "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "hello"}}, &s)
	if len(updates) != 1 || updates[0]["messageId"] != "beehive-assistant-2" {
		t.Fatalf("updates = %#v, want second message ID", updates)
	}
}

func TestAcpWireToolCompletionPayload(t *testing.T) {
	cases := []struct {
		name    string
		result  any
		isError any
		want    string
	}{
		{"text", map[string]any{"content": []any{map[string]any{"type": "text", "text": ""}, map[string]any{"type": "text", "text": "ok"}}}, false, `{"content":[{"type":"content","content":{"type":"text","text":"ok"}}],"sessionUpdate":"tool_call_update","status":"completed","toolCallId":"t"}`},
		{"empty output overrides content", map[string]any{"output": "", "content": []any{map[string]any{"type": "text", "text": "ignored"}}}, true, `{"sessionUpdate":"tool_call_update","status":"failed","toolCallId":"t"}`},
		{"array is not a result object", []any{map[string]any{"type": "text", "text": "ignored"}}, "true", `{"sessionUpdate":"tool_call_update","status":"completed","toolCallId":"t"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			updates := AcpWireUpdates(map[string]any{"type": "tool_execution_end", "toolCallId": "t", "result": tc.result, "isError": tc.isError}, nil)
			got, err := json.Marshal(updates[0])
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestAcpToolResultText(t *testing.T) {
	if got := AcpToolResultText(map[string]any{"content": []any{map[string]any{"type": "text", "text": "ok"}}}); got != "ok" {
		t.Fatal(got)
	}
}

func TestAcpIpythonRichOutputHandlesInvalidBase64Padding(t *testing.T) {
	got := acpIpythonRichOutput(map[string]any{"details": map[string]any{
		"attachments": []any{map[string]any{"data": "="}},
	}}).(map[string]any)
	attachments := got["attachments"].([]any)
	if bytes := attachments[0].(map[string]any)["bytes"]; bytes != uint64(0) {
		t.Fatalf("decoded byte length = %#v, want 0", bytes)
	}
}

func TestAcpWireUpdatesPreservePythonAndRichToolContract(t *testing.T) {
	start := AcpWireUpdates(map[string]any{"type": "tool_execution_start", "toolCallId": "p", "toolName": "ipython", "args": map[string]any{"code": "x=1", "hidden": true}}, &AcpWireMappingState{})
	if start[0]["title"] != "Python cell" || start[0]["rawInput"].(map[string]any)["code"] != "x=1" {
		t.Fatalf("python mapping: %#v", start[0])
	}
	end := AcpWireUpdates(map[string]any{"type": "tool_execution_end", "toolCallId": "p", "result": map[string]any{"text": "must be ignored", "details": map[string]any{"attachments": []any{map[string]any{"data": "aGVsbG8="}}, "diffs": []any{1, 2}}}}, &AcpWireMappingState{})
	if _, ok := end[0]["content"]; ok {
		t.Fatalf("unexpected text content: %#v", end[0])
	}
	meta := end[0]["_meta"].(map[string]any)[BeehiveMetaNamespace].(map[string]any)["ipython"].(map[string]any)
	if number(meta["diffCount"]) != 2 || number(meta["attachments"].([]any)[0].(map[string]any)["bytes"]) != 5 {
		t.Fatalf("rich output metadata: %#v", meta)
	}
}

func TestAcpWireBashEmptyRunIDCorrelatesOutput(t *testing.T) {
	s := AcpWireMappingState{}
	start := AcpWireUpdates(map[string]any{"type": "bash_start", "runId": "", "command": "echo hi"}, &s)
	output := AcpWireUpdates(map[string]any{"type": "bash_output", "chunk": "hi"}, &s)
	end := AcpWireUpdates(map[string]any{"type": "bash_end", "runId": "", "exitCode": float64(0)}, &s)
	for _, update := range []AcpSessionUpdate{start[0], output[0], end[0]} {
		if update["toolCallId"] != "beehive-bash-" {
			t.Fatalf("uncorrelated update: %#v", update)
		}
	}
}
