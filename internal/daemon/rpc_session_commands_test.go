package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// These response fixtures follow Rust rpc/session_commands.rs: assistant text is
// concatenated, while rename trims its input and returns no data field.
func TestRPCSessionStringResponses(t *testing.T) {
	manager := core.NewSessionManager(t.TempDir())
	instance := agent.NewAgent(agent.AgentOptions{})
	engine := &core.SessionEngine{Session: &core.AgentSession{Agent: instance, Session: manager}}
	writer := NewLineWriter(&bytes.Buffer{})
	defer writer.Close()
	session := NewRPCSession(&RPCEngineHandle{Engine: engine}, nil, writer)
	defer session.FireShutdown()
	state := &RPCState{Session: session}
	cases := []struct{ request, response string }{
		{`{"type":"get_last_assistant_text","id":"a"}`, `{"type":"response","command":"get_last_assistant_text","id":"a","success":true,"data":{"text":null}}`},
		{`{"type":"set_session_name","id":"b"}`, `{"type":"response","command":"set_session_name","id":"b","success":false,"error":"set_session_name requires a name"}`},
		{`{"type":"set_session_name","name":"   "}`, `{"type":"response","command":"set_session_name","success":false,"error":"Session name cannot be empty"}`},
		{`{"type":"set_session_name","name":"  my session  "}`, `{"type":"response","command":"set_session_name","success":true}`},
	}
	for _, tc := range cases {
		parsed := RPCParseLine(tc.request)
		if parsed.Command == nil {
			t.Fatalf("parse %s: %#v", tc.request, parsed.ParseError)
		}
		got, handled := rpcSessionCommand(context.Background(), state, *parsed.Command)
		var want map[string]any
		if err := json.Unmarshal([]byte(tc.response), &want); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		var normalized map[string]any
		if err := json.Unmarshal(raw, &normalized); err != nil {
			t.Fatal(err)
		}
		if !handled || !reflect.DeepEqual(normalized, want) {
			t.Errorf("%s: got %s, want %s", tc.request, raw, tc.response)
		}
	}
	if name := manager.GetSessionName(); name == nil || *name != "my session" {
		t.Fatalf("session name = %v", name)
	}
	instance.SetMessages([]agent.AgentMessage{{Role: "assistant", Content: json.RawMessage(`[{"type":"text","text":"hello "},{"type":"thinking","thinking":"hidden"},{"type":"text","text":"world"}]`)}})
	got, handled := rpcSessionCommand(context.Background(), state, RPCCommand{Command: "get_last_assistant_text"})
	want := map[string]any{"type": "response", "command": "get_last_assistant_text", "success": true, "data": map[string]any{"text": "hello world"}}
	if !handled || !reflect.DeepEqual(got, want) {
		t.Fatalf("assistant text response = %#v", got)
	}
}

func TestRPCGetMessagesEmptyWireShape(t *testing.T) {
	manager := core.NewSessionManager(t.TempDir())
	engine := &core.SessionEngine{Session: &core.AgentSession{Agent: agent.NewAgent(agent.AgentOptions{}), Session: manager}}
	writer := NewLineWriter(&bytes.Buffer{})
	defer writer.Close()
	session := NewRPCSession(&RPCEngineHandle{Engine: engine}, nil, writer)
	defer session.FireShutdown()
	response := handleRPCCommand(context.Background(), &RPCState{Session: session}, RPCCommand{Command: "get_messages"})
	raw, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"type":"response","command":"get_messages","success":true,"data":{"messages":[]}}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("response = %s, want empty messages array", raw)
	}
}

func TestRPCGetCommandsWireShape(t *testing.T) {
	manager := core.NewSessionManager(t.TempDir())
	engine := &core.SessionEngine{Session: &core.AgentSession{Agent: agent.NewAgent(agent.AgentOptions{}), Session: manager}}
	writer := NewLineWriter(&bytes.Buffer{})
	defer writer.Close()
	session := NewRPCSession(&RPCEngineHandle{Engine: engine}, nil, writer)
	defer session.FireShutdown()
	state := &RPCState{Session: session}
	check := func(want string) {
		t.Helper()
		response := handleRPCCommand(context.Background(), state, RPCCommand{Command: "get_commands"})
		raw, err := json.Marshal(response)
		if err != nil {
			t.Fatal(err)
		}
		var got, expected any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(want), &expected); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, expected) {
			t.Fatalf("response = %s, want %s", raw, want)
		}
	}
	check(`{"type":"response","command":"get_commands","success":true,"data":{"commands":[]}}`)
	hint, base := "<arg>", "/pkg"
	engine.PromptTemplates = []core.PromptTemplate{{Name: "ask", Description: "Ask", ArgumentHint: &hint, SourceInfo: core.SourceInfo{Path: "/ask.md", Source: "local", Scope: core.ScopeProject, Origin: core.OriginTopLevel}}}
	engine.Skills = []core.Skill{{Name: "review", SourceInfo: core.SourceInfo{Path: "/skill", Source: "package", Scope: core.ScopeUser, Origin: core.OriginPackage, BaseDir: &base}}}
	check(`{"type":"response","command":"get_commands","success":true,"data":{"commands":[{"name":"ask","source":"prompt","sourceInfo":{"path":"/ask.md","source":"local","scope":"project","origin":"topLevel","baseDir":null},"argumentHint":"<arg>","description":"Ask"},{"name":"skill:review","source":"skill","sourceInfo":{"path":"/skill","source":"package","scope":"user","origin":"package","baseDir":"/pkg"}}]}}`)
}

func TestRPCUserEntryTextJoinsTextBlocks(t *testing.T) {
	message := json.RawMessage(`{"role":"user","content":[{"type":"text","text":"first"},{"type":"image","data":"ignored","mimeType":"image/png"},{"type":"text","text":"second"}],"timestamp":1}`)
	text, user := rpcUserEntryText(message)
	if !user || text != "first second" {
		t.Fatalf("user entry text = %q, user = %v", text, user)
	}
}

func TestRPCSetSessionNameReleasesHandleOnce(t *testing.T) {
	manager := core.NewSessionManager(t.TempDir())
	instance := agent.NewAgent(agent.AgentOptions{})
	engine := &core.SessionEngine{Session: &core.AgentSession{Agent: instance, Session: manager}}
	writer := NewLineWriter(&bytes.Buffer{})
	defer writer.Close()
	session := NewRPCSession(&RPCEngineHandle{Engine: engine}, nil, writer)
	defer session.FireShutdown()
	response, handled := rpcSessionCommand(context.Background(), &RPCState{Session: session}, RPCCommand{
		Command: "set_session_name", Payload: map[string]any{"name": "renamed"},
	})
	if !handled || response["success"] != true {
		t.Fatalf("rename response = %#v, handled = %v", response, handled)
	}
}

func TestRPCSessionStatsCompactedResponse(t *testing.T) {
	manager := core.NewSessionManager(t.TempDir())
	if _, err := manager.AppendCompaction(types.CompactionEntry{Summary: "older history", Usage: &types.Usage{Input: 17, Output: 3, Cost: types.UsageCost{Total: 0.25}}}); err != nil {
		t.Fatal(err)
	}
	instance := agent.NewAgent(agent.AgentOptions{})
	instance.SetMessages([]agent.AgentMessage{
		{Role: "compactionSummary", Payload: map[string]any{"summary": "older history", "tokensBefore": 40}},
		{Role: "user", Content: json.RawMessage(`"hello world"`)},
	})
	engine := &core.SessionEngine{Session: &core.AgentSession{Agent: instance, Session: manager}}
	writer := NewLineWriter(&bytes.Buffer{})
	defer writer.Close()
	session := NewRPCSession(&RPCEngineHandle{Engine: engine, Model: types.Model{ContextWindow: 100}}, nil, writer)
	defer session.FireShutdown()
	got, handled := rpcSessionCommand(context.Background(), &RPCState{Session: session}, RPCCommand{Command: "get_session_stats"})
	want := map[string]any{"type": "response", "command": "get_session_stats", "success": true, "data": rpcSessionStats{
		"sessionFile": nil, "sessionId": manager.GetSessionID(), "userMessages": uint64(1), "assistantMessages": uint64(0),
		"toolCalls": uint64(0), "toolResults": uint64(0), "totalMessages": uint64(1),
		"tokens": map[string]uint64{"input": 17, "output": 3, "cacheRead": 0, "cacheWrite": 0, "total": 20}, "cost": 0.25,
		"contextUsage": map[string]any{"tokens": uint64(3), "contextWindow": uint64(100), "percent": float64(3)},
	}}
	if !handled || !reflect.DeepEqual(got, want) {
		t.Fatalf("compacted stats response = %#v, want %#v", got, want)
	}
}

func TestRPCLiveSessionStatsCountsCompactionSpend(t *testing.T) {
	manager := core.NewSessionManager(t.TempDir())
	_, err := manager.AppendCompaction(types.CompactionEntry{Summary: "summary", Usage: &types.Usage{Input: 17, Output: 3, Cost: types.UsageCost{Total: 0.25}}})
	if err != nil {
		t.Fatal(err)
	}
	stats := rpcLiveSessionStats(manager, nil, 0)
	want := map[string]uint64{"input": 17, "output": 3, "cacheRead": 0, "cacheWrite": 0, "total": 20}
	if !reflect.DeepEqual(stats["tokens"], want) || stats["cost"] != 0.25 {
		t.Fatalf("compaction spend = %#v, cost = %#v", stats["tokens"], stats["cost"])
	}
	if _, ok := stats["contextUsage"]; ok {
		t.Fatal("contextUsage must be omitted when the model has no context window")
	}
}

func TestRPCLiveSessionStatsInMemorySession(t *testing.T) {
	manager := core.NewSessionManager(t.TempDir())
	var user types.AgentMessage
	if err := json.Unmarshal([]byte(`{"role":"user","content":"hello","timestamp":1}`), &user); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AppendMessage(user); err != nil {
		t.Fatal(err)
	}
	var assistant types.AgentMessage
	if err := json.Unmarshal([]byte(`{"role":"assistant","content":[{"type":"toolCall","id":"call-1","name":"echo","arguments":{}}],"api":"openai-completions","provider":"openai","model":"fixture","usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},"stopReason":"toolUse","timestamp":2}`), &assistant); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AppendMessage(assistant); err != nil {
		t.Fatal(err)
	}
	messages := []json.RawMessage{
		json.RawMessage(`{"role":"user","content":"hello","timestamp":1}`),
		json.RawMessage(`{"role":"assistant","content":[{"type":"toolCall","id":"call-1","name":"echo","arguments":{}}],"api":"openai-completions","provider":"openai","model":"fixture","usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},"stopReason":"toolUse","timestamp":2}`),
		json.RawMessage(`{"role":"toolResult","toolCallId":"call-1","content":"ok","isError":false,"timestamp":3}`),
	}
	stats := rpcLiveSessionStats(manager, messages, 100)
	if stats["sessionFile"] != nil {
		t.Fatalf("in-memory session file should be null, got %#v", stats["sessionFile"])
	}
	if stats["sessionId"] != manager.GetSessionID() {
		t.Fatalf("session ID mismatch: %#v", stats["sessionId"])
	}
	for key, want := range map[string]uint64{"userMessages": 1, "assistantMessages": 1, "toolCalls": 1, "toolResults": 1, "totalMessages": 2} {
		if got := stats[key]; got != want {
			t.Errorf("%s = %#v, want %d", key, got, want)
		}
	}
	contextUsage, ok := stats["contextUsage"].(map[string]any)
	if !ok {
		t.Fatalf("context usage missing: %#v", stats["contextUsage"])
	}
	if contextUsage["contextWindow"] != uint64(100) {
		t.Fatalf("context window mismatch: %#v", contextUsage)
	}
}

func TestRPCSessionStatsWireOrder(t *testing.T) {
	manager := core.NewSessionManager(t.TempDir())
	instance := agent.NewAgent(agent.AgentOptions{})
	engine := &core.SessionEngine{Session: &core.AgentSession{Agent: instance, Session: manager}}
	var output bytes.Buffer
	writer := NewLineWriter(&output)
	session := NewRPCSession(&RPCEngineHandle{Engine: engine, Model: types.Model{ContextWindow: 100}}, nil, writer)
	defer session.FireShutdown()
	response, handled := rpcSessionCommand(context.Background(), &RPCState{Session: session}, RPCCommand{Command: "get_session_stats"})
	if !handled {
		t.Fatal("stats command not handled")
	}
	writer.Write(response)
	writer.Close()
	want := `{"type":"response","command":"get_session_stats","success":true,"data":{"sessionFile":null,"sessionId":"` + manager.GetSessionID() + `","userMessages":0,"assistantMessages":0,"toolCalls":0,"toolResults":0,"totalMessages":0,"tokens":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0},"cost":0.0,"contextUsage":{"tokens":0,"contextWindow":100,"percent":0.0}}}` + "\n"
	if got := output.String(); got != want {
		t.Fatalf("stats response = %s, want %s", got, want)
	}
}

func TestRPCSessionStatsCostIsFloatOnWire(t *testing.T) {
	manager := core.NewSessionManager(t.TempDir())
	raw, err := json.Marshal(rpcLiveSessionStats(manager, nil, 0))
	if err != nil {
		t.Fatal(err)
	}
	var stats map[string]json.RawMessage
	if err := json.Unmarshal(raw, &stats); err != nil {
		t.Fatal(err)
	}
	if string(stats["cost"]) != "0.0" {
		t.Fatalf("cost = %s, want 0.0", stats["cost"])
	}
}
