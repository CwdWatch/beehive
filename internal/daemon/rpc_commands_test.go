package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestRPCGetStateUsesAgentSnapshotModel(t *testing.T) {
	model := agent.Model{ID: "snapshot", Name: "Snapshot", API: "fixture", Provider: "test", BaseURL: "https://fixture.invalid", ContextWindow: 100}
	instance := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &model}})
	manager := core.NewSessionManager(t.TempDir())
	engine := &core.SessionEngine{Session: &core.AgentSession{Agent: instance, Session: manager}, GoalDriver: core.NewGoalDriver()}
	writer := NewLineWriter(&bytes.Buffer{})
	defer writer.Close()
	session := NewRPCSession(&RPCEngineHandle{Engine: engine, Model: types.Model{ID: "handle"}}, nil, writer)
	defer session.FireShutdown()
	response := rpcGetState(&RPCState{Session: session}, RPCCommand{Command: "get_state"})
	wire, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Data struct {
			Model agent.Model `json:"model"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatal(err)
	}
	decoded.Data.Model.BaseURL = model.BaseURL // Rust spells this field base_url.
	if decoded.Data.Model != model {
		t.Fatalf("model = %#v, want %#v", decoded.Data.Model, model)
	}
	var object map[string]any
	if err := json.Unmarshal(wire, &object); err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Data struct {
			Model json.RawMessage `json:"model"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wire, &raw); err != nil {
		t.Fatal(err)
	}
	want := `{"id":"snapshot","name":"Snapshot","api":"fixture","provider":"test","base_url":"https://fixture.invalid","reasoning":false,"cost":{"input":0.0,"output":0.0,"cacheRead":0.0,"cacheWrite":0.0,"total":0.0},"contextWindow":100,"maxTokens":0}`
	if got := string(raw.Data.Model); got != want {
		t.Fatalf("model wire = %s, want %s", got, want)
	}
	modelWire := object["data"].(map[string]any)["model"].(map[string]any)
	if modelWire["base_url"] != model.BaseURL {
		t.Fatalf("Rust model response requires base_url: %s", wire)
	}
	if _, ok := modelWire["baseUrl"]; ok {
		t.Fatalf("Rust model response must not contain baseUrl: %s", wire)
	}
}

// Concurrent state reads and toggles share the session's compaction lock, as in Rust.
func TestRPCAutoCompactionConcurrentState(t *testing.T) {
	manager := core.NewSessionManager(t.TempDir())
	engine := &core.SessionEngine{Session: &core.AgentSession{Agent: agent.NewAgent(agent.AgentOptions{}), Session: manager}, GoalDriver: core.NewGoalDriver()}
	writer := NewLineWriter(&bytes.Buffer{})
	defer writer.Close()
	session := NewRPCSession(&RPCEngineHandle{Engine: engine}, nil, writer)
	defer session.FireShutdown()
	state := &RPCState{Session: session}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			rpcSetAutoCompaction(state, RPCCommand{Command: "set_auto_compaction", Payload: map[string]any{"enabled": i%2 == 0}})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			rpcGetState(state, RPCCommand{Command: "get_state"})
		}
	}()
	wg.Wait()
}

func TestRPCCompactionFrameOmitsAbsentOptionals(t *testing.T) {
	start := RPCCompactionFrame("compaction_start", nil, nil)
	wantStart := map[string]any{"type": "compaction_start", "reason": "requested"}
	if !reflect.DeepEqual(start, wantStart) {
		t.Fatalf("start frame = %#v, want %#v", start, wantStart)
	}
	result := map[string]any{"tokensBefore": 12}
	end := RPCCompactionFrame("compaction_end", nil, result)
	wantEnd := map[string]any{"type": "compaction_end", "reason": "requested", "result": result, "aborted": false, "willRetry": false}
	if !reflect.DeepEqual(end, wantEnd) {
		t.Fatalf("end frame = %#v, want %#v", end, wantEnd)
	}
}

func TestRPCSessionActionsSnapshotAndQueueModeNames(t *testing.T) {
	instance := agent.NewAgent(agent.AgentOptions{})
	state := agent.AgentStateSnapshot{IsStreaming: true}
	got := rpcSessionActionsSnapshot(instance, state)
	want := rpcSessionActions{
		QueuedCount: 0,
		Steering:    []string{},
		FollowUps:   []string{},
		Active:      map[string]string{"kind": "turn", "phase": "running"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("snapshot=%#v want=%#v", got, want)
	}
	for _, test := range []struct {
		mode agent.QueueMode
		want string
	}{{agent.QueueAll, "all"}, {agent.QueueOneAtATime, "one-at-a-time"}} {
		got, ok := rpcQueueModeWireName(test.mode)
		if !ok || got != test.want {
			t.Fatalf("mode %v = %q, %v; want %q", test.mode, got, ok, test.want)
		}
	}
	if _, ok := rpcQueueModeWireName(agent.QueueMode(255)); ok {
		t.Fatal("invalid queue mode was accepted")
	}
}

func TestRPCGetStateSessionActionsWireOrder(t *testing.T) {
	instance := agent.NewAgent(agent.AgentOptions{})
	instance.Steer(agent.SingleAgentMessage(agent.User("steer")))
	instance.FollowUp(agent.SingleAgentMessage(agent.User("follow")))
	engine := &core.SessionEngine{Session: &core.AgentSession{Agent: instance, Session: core.NewSessionManager(t.TempDir())}, GoalDriver: core.NewGoalDriver()}
	writer := NewLineWriter(&bytes.Buffer{})
	defer writer.Close()
	session := NewRPCSession(&RPCEngineHandle{Engine: engine}, nil, writer)
	defer session.FireShutdown()
	response := handleRPCCommand(context.Background(), &RPCState{Session: session}, RPCCommand{Command: "get_state"})
	wire, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	want := `"sessionActions":{"queuedCount":2,"steering":["steer"],"followUps":["follow"]}`
	if !bytes.Contains(wire, []byte(want)) {
		t.Fatalf("sessionActions wire = %s, want %s", wire, want)
	}
}

func TestRPCCompactionFrameIncludesInstructions(t *testing.T) {
	instructions := "keep details"
	frame := RPCCompactionFrame("compaction_start", &instructions, nil)
	if frame["customInstructions"] != instructions {
		t.Fatalf("customInstructions = %#v, want %q", frame["customInstructions"], instructions)
	}
}

func TestRPCSettingsCommandsVisibleInGetState(t *testing.T) {
	dir := t.TempDir()
	model := types.Model{ID: "fixture", Provider: "fixture", Reasoning: true}
	engine := &core.SessionEngine{Session: &core.AgentSession{Agent: agent.NewAgent(agent.AgentOptions{}), Session: core.NewSessionManager(dir)}, GoalDriver: core.NewGoalDriver()}
	writer := NewLineWriter(&bytes.Buffer{})
	defer writer.Close()
	session := NewRPCSession(&RPCEngineHandle{Engine: engine, Model: model}, nil, writer)
	defer session.FireShutdown()
	state := &RPCState{Session: session, CWD: dir, AgentDir: dir}
	for _, tc := range []struct {
		command, field string
		payload        map[string]any
		want           any
	}{
		{"set_steering_mode", "steeringMode", map[string]any{"mode": "all"}, "all"},
		{"set_follow_up_mode", "followUpMode", map[string]any{"mode": "one-at-a-time"}, "one-at-a-time"},
		{"set_auto_compaction", "autoCompactionEnabled", map[string]any{"enabled": false}, false},
	} {
		response := handleRPCCommand(context.Background(), state, RPCCommand{Command: tc.command, Payload: tc.payload})
		if response["success"] != true {
			t.Fatalf("%s: %#v", tc.command, response)
		}
		data := handleRPCCommand(context.Background(), state, RPCCommand{Command: "get_state"})["data"].(map[string]any)
		if data[tc.field] != tc.want {
			t.Fatalf("after %s, %s = %#v, want %#v", tc.command, tc.field, data[tc.field], tc.want)
		}
	}
	for _, tc := range []struct {
		command RPCCommand
		want    agent.ThinkingLevel
	}{
		{RPCCommand{Command: "set_thinking_level", Payload: map[string]any{"level": "low"}}, agent.ThinkingLevel("low")},
		{RPCCommand{Command: "cycle_thinking_level"}, agent.ThinkingLevel("medium")},
	} {
		response := handleRPCCommand(context.Background(), state, tc.command)
		if response["success"] != true {
			t.Fatalf("%s: %#v", tc.command.Command, response)
		}
		data := handleRPCCommand(context.Background(), state, RPCCommand{Command: "get_state"})["data"].(map[string]any)
		if data["thinkingLevel"] != tc.want {
			t.Fatalf("after %s: %#v, want %s", tc.command.Command, data["thinkingLevel"], tc.want)
		}
	}
}
