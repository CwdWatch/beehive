package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// These tests pin the selection/cycling rules used by rpcModelCommand against
// temporary catalog, auth, and settings fixtures; no user configuration is read.
func TestRPCModelSelectionAndThinkingCycle(t *testing.T) {
	levels := types.GetSupportedThinkingLevels(&types.Model{Reasoning: true})
	if len(levels) < 2 {
		t.Fatalf("expected reasoning levels, got %v", levels)
	}
	current := types.ModelThinkingLevel("invalid")
	next := levels[0]
	for i, level := range levels {
		if level == current {
			next = levels[(i+1)%len(levels)]
			break
		}
	}
	if next != levels[0] {
		t.Fatalf("unknown current level should cycle to first: got %q want %q", next, levels[0])
	}
	plain := types.Model{Reasoning: false}
	if got := types.GetSupportedThinkingLevels(&plain); len(got) != 1 || got[0] != types.ThinkingLevelOff {
		t.Fatalf("non-reasoning model levels = %v", got)
	}
}

func TestRPCSetModelUpdatesTurnBoundaryFacts(t *testing.T) {
	t.Setenv("BEEHIVE_RPC_FIXTURE_KEY", "fixture-key")
	dir := t.TempDir()
	const provider = "fixture-rpc"
	const model = "fixture-model"
	const catalog = `{"providers":{"fixture-rpc":{"baseUrl":"https://example.invalid","apiKey":"BEEHIVE_RPC_FIXTURE_KEY","api":"openai-completions","models":[{"id":"fixture-model","name":"Fixture Model","input":["text","image"],"contextWindow":10000,"maxTokens":1000}]}}}`
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(catalog), 0o600); err != nil {
		t.Fatal(err)
	}
	boundary := core.NewTurnBoundaryRequests()
	previousWindow := uint64(20000)
	boundary.Bind(core.TurnBoundaryRuntime{ModelInfo: core.ModelInfo{ID: "old", Provider: "old"}, ContextWindow: &previousWindow})
	initial := agent.Model{ID: "old", Name: "Old", API: "openai-completions", Provider: "old", BaseURL: "https://old.invalid", ContextWindow: 20000, Cost: agent.UsageCost{Input: 1, Output: 1e-6, CacheRead: 1e15, CacheWrite: 1e16}}
	engine := &core.SessionEngine{
		Session:      &core.AgentSession{Agent: agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &initial}}), Session: core.NewSessionManager(dir)},
		TurnBoundary: boundary,
		GoalDriver:   core.NewGoalDriver(),
	}
	writer := NewLineWriter(&bytes.Buffer{})
	defer writer.Close()
	session := NewRPCSession(&RPCEngineHandle{Engine: engine, ProviderTarget: &core.ProviderTargetSlot{}}, nil, writer)
	defer session.FireShutdown()
	state := &RPCState{AgentDir: dir, CWD: dir, Session: session}
	assertModel := func(wantProvider, wantID, wantBaseURL string) {
		t.Helper()
		response := rpcGetState(state, RPCCommand{Command: "get_state"})
		wire, err := json.Marshal(response)
		if err != nil {
			t.Fatal(err)
		}
		if wantID == "old" && !bytes.Contains(wire, []byte(`"cost":{"input":1.0,"output":1e-6,"cacheRead":1000000000000000.0,"cacheWrite":1e+16,"total":0.0}`)) {
			t.Fatalf("get_state model cost wire = %s", wire)
		}
		var got struct {
			Data struct {
				Model struct {
					Provider string `json:"provider"`
					ID       string `json:"id"`
					BaseURL  string `json:"base_url"`
				} `json:"model"`
			} `json:"data"`
		}
		if err := json.Unmarshal(wire, &got); err != nil {
			t.Fatal(err)
		}
		if got.Data.Model.Provider != wantProvider || got.Data.Model.ID != wantID || got.Data.Model.BaseURL != wantBaseURL {
			t.Fatalf("get_state model = %+v, want %s/%s at %s", got.Data.Model, wantProvider, wantID, wantBaseURL)
		}
	}
	assertModel("old", "old", "https://old.invalid")
	response, handled := rpcModelCommand(t.Context(), state, RPCCommand{Command: "set_model", Payload: map[string]any{"provider": provider, "modelId": model}})
	if !handled || response["success"] != true {
		t.Fatalf("set_model response = %#v, handled = %v", response, handled)
	}
	assertModel(provider, model, "https://example.invalid")
	window := uint64(10000)
	want := &core.TurnBoundaryRuntime{ModelInfo: core.ModelInfo{ID: model, Provider: provider, Input: []types.ModelInput{"text", "image"}}, ContextWindow: &window}
	if got := boundary.Bound(); !reflect.DeepEqual(got, want) {
		t.Fatalf("turn boundary = %+v, want %+v", got, want)
	}
}

func TestRPCSetModelOnlySelectsAvailableModels(t *testing.T) {
	t.Setenv("BEEHIVE_TEST_MISSING_MODEL_KEY", "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(`{"providers":{"fixture-no-auth":{"baseUrl":"https://example.invalid","apiKey":"BEEHIVE_TEST_MISSING_MODEL_KEY","api":"openai-completions","models":[{"id":"fixture-model","name":"Fixture Model","contextWindow":10000,"maxTokens":1000}]}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	engine := &core.SessionEngine{Session: &core.AgentSession{Agent: agent.NewAgent(agent.AgentOptions{}), Session: core.NewSessionManager(dir)}}
	writer := NewLineWriter(&bytes.Buffer{})
	defer writer.Close()
	session := NewRPCSession(&RPCEngineHandle{Engine: engine}, nil, writer)
	defer session.FireShutdown()
	state := &RPCState{AgentDir: dir, CWD: dir, Session: session}
	response, handled := rpcModelCommand(context.Background(), state, RPCCommand{Command: "set_model", Payload: map[string]any{"provider": "fixture-no-auth", "modelId": "fixture-model"}})
	if !handled || response["success"] != false || response["error"] != "Model not found: fixture-no-auth/fixture-model" {
		t.Fatalf("set_model response = %#v, handled = %v", response, handled)
	}
}

func TestRPCGetAvailableModelsDoesNotRequireEngine(t *testing.T) {
	state := &RPCState{AgentDir: t.TempDir()}
	state.ModelOps.Lock()
	defer state.ModelOps.Unlock()
	response, handled := rpcModelCommand(context.Background(), state, RPCCommand{Command: "get_available_models"})
	if !handled || response["success"] != true {
		t.Fatalf("get_available_models response = %#v, handled = %v", response, handled)
	}
	data, ok := response["data"].(map[string]any)
	if !ok || data["models"] == nil {
		t.Fatalf("get_available_models data = %#v", response["data"])
	}
}

func TestRPCModelSettingsPersistenceFixture(t *testing.T) {
	dir := t.TempDir()
	agentDir := filepath.Join(dir, "agent")
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manager := core.CreateSettingsManager(dir, agentDir)
	if err := manager.SetDefaultModelAndProvider("openai", "fixture-model"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(agentDir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got["defaultProvider"] != "openai" || got["defaultModel"] != "fixture-model" {
		t.Fatalf("persisted default model/provider = %#v / %#v", got["defaultModel"], got["defaultProvider"])
	}
}

func TestRPCSettingsWriteFailureDoesNotChangeLiveState(t *testing.T) {
	t.Setenv("BEEHIVE_RPC_FIXTURE_KEY", "fixture-key")
	for _, tc := range []struct {
		name    string
		payload map[string]any
	}{
		{"set_model", map[string]any{"provider": "fixture-rpc", "modelId": "fixture-model"}},
		{"set_thinking_level", map[string]any{"level": "high"}},
		{"set_steering_mode", map[string]any{"mode": "all"}},
		{"set_follow_up_mode", map[string]any{"mode": "all"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			catalog := `{"providers":{"fixture-rpc":{"baseUrl":"https://example.invalid","apiKey":"BEEHIVE_RPC_FIXTURE_KEY","api":"openai-completions","models":[{"id":"fixture-model","name":"Fixture Model","contextWindow":10000,"maxTokens":1000}]}}}`
			if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(catalog), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "settings.json.lock"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			initial := agent.Model{ID: "old", Provider: "old"}
			loop := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &initial}})
			loop.SetSteeringMode(agent.QueueOneAtATime)
			loop.SetFollowUpMode(agent.QueueOneAtATime)
			engine := &core.SessionEngine{Session: &core.AgentSession{Agent: loop, Session: core.NewSessionManager(dir)}, TurnBoundary: core.NewTurnBoundaryRequests()}
			writer := NewLineWriter(&bytes.Buffer{})
			defer writer.Close()
			handle := &RPCEngineHandle{Engine: engine, Model: types.Model{ID: "old", Provider: "old", Reasoning: true}, ProviderTarget: &core.ProviderTargetSlot{}}
			session := NewRPCSession(handle, nil, writer)
			defer session.FireShutdown()
			state := &RPCState{AgentDir: dir, CWD: dir, Session: session}
			before := loop.State()
			response, handled := rpcModelCommand(t.Context(), state, RPCCommand{Command: tc.name, Payload: tc.payload})
			if !handled || response["success"] != false {
				t.Fatalf("response = %#v, handled = %v", response, handled)
			}
			if got := loop.State(); got.Model != before.Model || got.ThinkingLevel != before.ThinkingLevel {
				t.Fatalf("live state changed: before=%+v after=%+v", before, got)
			}
			if loop.SteeringMode() != agent.QueueOneAtATime || loop.FollowUpMode() != agent.QueueOneAtATime {
				t.Fatal("queue mode changed after failed write")
			}
			if handle.Model.ID != "old" || handle.ProviderTarget.Value != nil {
				t.Fatal("model target changed after failed write")
			}
		})
	}
}
