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
		{Role: "compactionSummary", Payload: map[string]any{"summary": "older history", "tokensBefore": 40, "retainedMessageCount": 1.0}},
		{Assistant: &agent.AssistantMessage{Usage: agent.Usage{Input: 40}}},
		{Role: "user", Content: json.RawMessage(`"hello world!!"`)},
	})
	engine := &core.SessionEngine{Session: &core.AgentSession{Agent: instance, Session: manager}}
	writer := NewLineWriter(&bytes.Buffer{})
	defer writer.Close()
	session := NewRPCSession(&RPCEngineHandle{Engine: engine, Model: types.Model{ContextWindow: 100}}, nil, writer)
	defer session.FireShutdown()
	got, handled := rpcSessionCommand(context.Background(), &RPCState{Session: session}, RPCCommand{Command: "get_session_stats"})
	cost, percent := json.Number("0.25"), json.Number("8.0")
	want := map[string]any{"type": "response", "command": "get_session_stats", "success": true, "data": rpcSessionStats{
		SessionID: manager.GetSessionID(), UserMessages: 1, AssistantMessages: 1, TotalMessages: 2,
		Tokens: rpcStatsTokens{Input: 17, Output: 3, Total: 20}, Cost: &cost,
		ContextUsage: &rpcStatsContextUsage{Tokens: 8, ContextWindow: 100, Percent: &percent, Estimated: true},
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
	want := rpcStatsTokens{Input: 17, Output: 3, Total: 20}
	if stats.Tokens != want || stats.Cost == nil || *stats.Cost != "0.25" {
		t.Fatalf("compaction spend = %#v, cost = %#v", stats.Tokens, stats.Cost)
	}
	if stats.ContextUsage != nil {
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
	var messages []agent.AgentMessage
	if err := json.Unmarshal([]byte(`[{"role":"user","content":"hello","timestamp":1},
{"role":"assistant","content":[{"type":"toolCall","id":"call-1","name":"echo","arguments":{}}],"api":"openai-completions","provider":"openai","model":"fixture","usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},"stopReason":"toolUse","timestamp":2},
{"role":"toolResult","toolCallId":"call-1","content":[{"type":"text","text":"ok"}],"isError":false,"timestamp":3}]`), &messages); err != nil {
		t.Fatal(err)
	}
	stats := rpcLiveSessionStats(manager, messages, 100)
	if stats.SessionFile != nil || stats.SessionID != manager.GetSessionID() {
		t.Fatalf("in-memory session identity = %#v", stats)
	}
	if stats.UserMessages != 1 || stats.AssistantMessages != 1 || stats.ToolCalls != 1 || stats.ToolResults != 1 || stats.TotalMessages != 2 {
		t.Fatalf("message counts = %#v", stats)
	}
	if stats.ContextUsage == nil || stats.ContextUsage.ContextWindow != 100 {
		t.Fatalf("context usage = %#v", stats.ContextUsage)
	}
}

func TestRPCLiveSessionStatsContextUsageFloatWire(t *testing.T) {
	manager := core.NewSessionManager(t.TempDir())
	messages := []agent.AgentMessage{{Role: "user", Content: json.RawMessage(`"x"`)}}
	stats := rpcLiveSessionStats(manager, messages, 2_000_000)
	raw, err := json.Marshal(stats.ContextUsage)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"tokens":1,"contextWindow":2000000,"percent":0.000049999999999999996}`
	if string(raw) != want {
		t.Fatalf("context usage = %s, want %s", raw, want)
	}
}

func TestRPCSessionStatsTypedWire(t *testing.T) {
	cost, percent := json.Number("1.0"), json.Number("50.0")
	stats := rpcSessionStats{SessionID: "id", Tokens: rpcStatsTokens{Input: 2, Total: 2}, Cost: &cost, ContextUsage: &rpcStatsContextUsage{Tokens: 2, ContextWindow: 4, Percent: &percent}}
	raw, err := json.Marshal(stats)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"sessionFile":null,"sessionId":"id","userMessages":0,"assistantMessages":0,"toolCalls":0,"toolResults":0,"totalMessages":0,"tokens":{"input":2,"output":0,"cacheRead":0,"cacheWrite":0,"total":2},"cost":1.0,"contextUsage":{"tokens":2,"contextWindow":4,"percent":50.0}}`
	if string(raw) != want {
		t.Fatalf("stats = %s, want %s", raw, want)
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

func TestRPCSessionStatsCostExponentWire(t *testing.T) {
	for _, tc := range []struct {
		cost float64
		want string
	}{{1e-6, "1e-6"}, {1e15, "1000000000000000.0"}} {
		manager := core.NewSessionManager(t.TempDir())
		if _, err := manager.AppendCompaction(types.CompactionEntry{Summary: "summary", Usage: &types.Usage{Cost: types.UsageCost{Total: types.JsNumber(tc.cost)}}}); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(rpcLiveSessionStats(manager, nil, 0))
		if err != nil {
			t.Fatal(err)
		}
		var stats map[string]json.RawMessage
		if err := json.Unmarshal(raw, &stats); err != nil {
			t.Fatal(err)
		}
		if got := string(stats["cost"]); got != tc.want {
			t.Errorf("cost %g = %s, want %s", tc.cost, got, tc.want)
		}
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

func TestRPCSwitchRestoresCompactedMessagesWireShape(t *testing.T) {
	makeHandle := func() *RPCEngineHandle {
		loop := agent.NewAgent(agent.AgentOptions{})
		session := core.NewAgentSession(loop, core.NewSessionManager(t.TempDir()), nil)
		return &RPCEngineHandle{Engine: &core.SessionEngine{Session: session, Provisioner: core.NewIpythonKernelProvisioner(core.KernelProvisionerOptions{})}}
	}
	entries := core.ParseSessionEntries(`{"type":"compaction","id":"c","parentId":null,"timestamp":"2024-01-01T00:00:00Z","summary":"saved summary","firstKeptEntryId":"","tokensBefore":42}`)
	writer := NewLineWriter(&bytes.Buffer{})
	defer writer.Close()
	session := NewRPCSession(makeHandle(), func(_ context.Context, request RPCEngineRequest) (*RPCEngineHandle, error) {
		handle := makeHandle()
		if err := handle.Engine.Session.RebuildBranchContext(entries); err != nil {
			return nil, err
		}
		return handle, nil
	}, writer)
	defer session.FireShutdown()
	state := &RPCState{Session: session}
	switched := handleRPCCommand(context.Background(), state, RPCCommand{Command: "switch_session", Payload: map[string]any{"sessionPath": "saved.jsonl"}})
	if switched["success"] != true {
		t.Fatalf("switch = %#v", switched)
	}
	response := handleRPCCommand(context.Background(), state, RPCCommand{Command: "get_messages"})
	raw, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"type":"response","command":"get_messages","success":true,"data":{"messages":[{"role":"compactionSummary","summary":"saved summary","tokensBefore":42,"retainedMessageCount":0,"timestamp":1704067200000}]}}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("response = %s", raw)
	}
}
