package ai

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestConvertGoogleMessagesPreservesValidSignaturesAndGroupsFunctionResponses(t *testing.T) {
	signature := "AQ=="
	args := types.NewOrderedObject()
	args.Set("city", json.RawMessage(`"London"`))
	model := &Model{ID: "gemini-3-pro", Provider: APIGoogleGenerativeAI}
	context := &Context{Messages: []types.Message{
		{User: &types.UserMessage{Content: types.UserContent{Text: "hello"}}},
		{Assistant: &types.AssistantMessage{Provider: APIGoogleGenerativeAI, Model: "gemini-3-pro", Content: []types.AssistantContentBlock{{Type: "thinking", Thinking: &types.ThinkingContent{Thinking: "plan", ThinkingSignature: &signature}}, {Type: "toolCall", ToolCall: &types.ToolCall{ID: "call-1", Name: "lookup", Arguments: args, ThoughtSignature: &signature}}, {Type: "toolCall", ToolCall: &types.ToolCall{ID: "call-2", Name: "lookup", Arguments: args}}}}},
		{ToolResult: &types.ToolResultMessage{ToolCallID: "call-1", ToolName: "lookup", Content: []types.UserContentBlock{{Type: "text", Text: "first"}, {Raw: json.RawMessage(`{"type":"unknown","text":"not tool output"}`)}}}},
		{ToolResult: &types.ToolResultMessage{ToolCallID: "call-2", ToolName: "lookup", Content: []types.UserContentBlock{{Type: "text", Text: "second"}}}},
	}}
	got := convertGoogleMessages(model, context)
	if len(got) != 3 {
		t.Fatalf("content turns = %#v", got)
	}
	assistant := got[1].(map[string]any)
	parts := assistant["parts"].([]any)
	thought := parts[0].(map[string]any)
	if thought["thought"] != true || thought["thoughtSignature"] != "AQ==" {
		t.Fatalf("thinking part = %#v", thought)
	}
	function := parts[1].(map[string]any)["functionCall"].(map[string]any)
	if function["name"] != "lookup" || function["id"] != nil {
		t.Fatalf("function call = %#v", function)
	}
	last := got[2].(map[string]any)
	functionParts := last["parts"].([]any)
	if len(functionParts) != 2 {
		t.Fatalf("function responses = %#v; full content = %#v", functionParts, got)
	}
	for i, expected := range []string{"first", "second"} {
		response := functionParts[i].(map[string]any)["functionResponse"].(map[string]any)
		if response["name"] != "lookup" || response["response"].(map[string]any)["output"] != expected {
			t.Fatalf("response %d = %#v", i, response)
		}
	}
}

func TestConvertGoogleToolsStripsUnsupportedOpenAPIMetadata(t *testing.T) {
	tools := []Tool{{Name: "lookup", Parameters: json.RawMessage(`{"type":"object","$schema":"meta","properties":{"q":{"type":"string","$comment":"meta"}},"definitions":{"old":{}}}`)}}
	got := convertGoogleTools(tools, true)
	declarations := got[0].(map[string]any)["functionDeclarations"].([]any)
	schema := declarations[0].(map[string]any)["parameters"].(map[string]any)
	if _, ok := schema["$schema"]; ok {
		t.Fatalf("schema retained $schema: %#v", schema)
	}
	if _, ok := schema["definitions"]; ok {
		t.Fatalf("schema retained definitions: %#v", schema)
	}
	props := schema["properties"].(map[string]any)
	if _, ok := props["q"].(map[string]any)["$comment"]; ok {
		t.Fatalf("property retained $comment: %#v", props)
	}
}

func TestConvertGoogleToolsPreservesLargeIntegerSchemaValues(t *testing.T) {
	tools := []Tool{{Name: "lookup", Parameters: json.RawMessage(`{"type":"object","properties":{"id":{"type":"integer","maximum":9007199254740993}}}`)}}
	for _, useParameters := range []bool{false, true} {
		got, err := json.Marshal(convertGoogleTools(tools, useParameters))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got), `"maximum":9007199254740993`) {
			t.Fatalf("useParameters=%v: schema integer changed: %s", useParameters, got)
		}
	}
}
