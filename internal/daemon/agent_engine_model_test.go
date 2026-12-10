package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestDaemonSwitchThinkingLevelUpdatesLiveAgent(t *testing.T) {
	model := types.Model{ID: "reasoning", Provider: "fixture", Api: "openai-completions", Reasoning: true}
	loop := agent.NewAgent(agent.AgentOptions{})
	loop.SetThinkingLevel(agent.ThinkingLevel("high"))
	engine := &AgentSessionEngine{
		modelSelection: NewModelSelectionState(EngineModelSelection{Provider: &model.Provider, Model: &model.ID}),
		modelRegistry:  core.NewModelRegistry([]types.Model{model}, nil),
		coreState:      CoreSessionState{state: coreBuilt, handles: &BuiltHandles{TurnAgent: loop}},
	}
	engine.publishCoreStateLocked()
	if !engine.SwitchThinkingLevel("low") || loop.State().ThinkingLevel != agent.ThinkingLevel("low") {
		t.Fatalf("live thinking level = %q, want low", loop.State().ThinkingLevel)
	}
}

func TestDaemonRejectedModelSwitchPreservesSelection(t *testing.T) {
	for _, direct := range []bool{false, true} {
		t.Run(fmt.Sprintf("resolved=%v", direct), func(t *testing.T) {
			previous := types.Model{ID: "previous", Provider: "fixture", Api: "openai-completions", Reasoning: true}
			next := types.Model{ID: "next", Provider: "fixture", Api: "openai-completions"}
			engine := &AgentSessionEngine{
				config:         AgentEngineConfig{CWD: t.TempDir(), AgentDir: t.TempDir()},
				modelSelection: NewModelSelectionState(EngineModelSelection{Provider: &previous.Provider, Model: &previous.ID}),
				modelRegistry:  core.NewModelRegistry([]types.Model{previous, next}, nil),
				modelApply:     func(types.Model, string) error { return fmt.Errorf("installation rejected") },
			}
			engine.modelSelection.CacheEffectiveThinking("high")
			var success bool
			if direct {
				success = engine.switchResolvedModel(next)
			} else {
				success = engine.SwitchModel(EngineModelSelection{Provider: &next.Provider, Model: &next.ID})
			}
			if success {
				t.Fatal("switch succeeded despite rejected installation")
			}
			selection := engine.modelSelection.Current()
			if *selection.Provider != previous.Provider || *selection.Model != previous.ID {
				t.Fatalf("rejected switch changed selection: %+v", selection)
			}
			if level, ok := engine.modelSelection.EffectiveThinking(); !ok || level != "high" {
				t.Fatalf("rejected switch changed cached thinking: %q, %v", level, ok)
			}
		})
	}
}

func TestDaemonSwitchModelRefreshesLiveAgentAndBoundary(t *testing.T) {
	model := types.Model{ID: "next", Name: "Next", Provider: "fixture", Api: "openai-completions", ContextWindow: 12000}
	boundary := core.NewTurnBoundaryRequests()
	boundary.Bind(core.TurnBoundaryRuntime{ModelInfo: core.ModelInfo{ID: "previous"}})
	loop := agent.NewAgent(agent.AgentOptions{})
	loop.SetModelAndThinkingLevel(agent.Model{ID: "previous"}, agent.ThinkingLevel("high"))
	built := &core.SessionEngine{TurnBoundary: boundary, Session: &core.AgentSession{Agent: loop}}
	engine := &AgentSessionEngine{
		modelSelection: NewModelSelectionState(EngineModelSelection{}),
		modelRegistry:  core.NewModelRegistry([]types.Model{model}, nil),
		coreState:      CoreSessionState{state: coreBuilt, handles: BuiltHandlesOf(built)},
	}
	engine.publishCoreStateLocked()
	engine.modelSelection.CacheEffectiveThinking("high") // Computed for the previous model.
	if !engine.SwitchModel(EngineModelSelection{Provider: &model.Provider, Model: &model.ID}) {
		t.Fatal("daemon rejected the replacement model")
	}
	live := loop.State()
	if live.Model.ID != model.ID || live.Model.Provider != model.Provider || live.ThinkingLevel != agent.ThinkingLevel("off") {
		t.Fatalf("live agent has model %s/%s and thinking %q, want %s/%s with thinking off", live.Model.Provider, live.Model.ID, live.ThinkingLevel, model.Provider, model.ID)
	}
	got := boundary.Bound()
	if got.ModelInfo.ID != model.ID || got.ModelInfo.Provider != model.Provider || got.ContextWindow == nil || *got.ContextWindow != model.ContextWindow {
		t.Fatalf("live boundary still has stale model facts: %+v", got)
	}
}

func TestResolveModelAcceptsQualifiedSelectorWithExplicitProvider(t *testing.T) {
	model := types.Model{ID: "example-v2", Name: "Example", Provider: "provider", Api: "openai-completions"}
	engine := &AgentSessionEngine{
		modelSelection: NewModelSelectionState(EngineModelSelection{
			Provider: modelStringPtr("PROVIDER"),
			Model:    modelStringPtr("Provider/example-v2"),
		}),
		modelRegistry: core.NewModelRegistry([]types.Model{model}, nil),
	}
	got, err := engine.ResolveModel()
	if err != nil || got.Provider != model.Provider || got.ID != model.ID {
		t.Fatalf("resolved %s/%s (%v), want %s/%s", got.Provider, got.ID, err, model.Provider, model.ID)
	}
}

func TestResolveModelRejectsRemovedDefaultProvider(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"defaultProvider":"google","defaultModel":"gemini"}`), 0600); err != nil {
		t.Fatal(err)
	}
	model := types.Model{ID: "available", Provider: "openai"}
	engine := &AgentSessionEngine{
		config:         AgentEngineConfig{CWD: t.TempDir(), AgentDir: dir},
		modelSelection: NewModelSelectionState(EngineModelSelection{}),
		modelRegistry:  core.NewModelRegistry([]types.Model{model}, []string{"openai"}),
	}
	_, err := engine.ResolveModel()
	if err == nil || !strings.Contains(err.Error(), "google") {
		t.Fatalf("expected removed default provider error, got %v", err)
	}
}

func TestResolveModelUsesConfiguredStartupScope(t *testing.T) {
	models := []types.Model{
		{ID: "first", Name: "First", Provider: "provider", Api: "openai-completions"},
		{ID: "second", Name: "Second", Provider: "provider", Api: "openai-completions"},
	}
	engine := &AgentSessionEngine{
		config:         AgentEngineConfig{CWD: t.TempDir(), AgentDir: t.TempDir()},
		modelSelection: NewModelSelectionState(EngineModelSelection{}),
		modelRegistry:  core.NewModelRegistry(models, []string{"provider"}),
	}
	engine.ConfigureStartupScope(StartupScope{ScopedModels: []ScopedModel{{Model: models[1]}, {Model: models[0]}}})
	got, err := engine.ResolveModel()
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "second" {
		t.Fatalf("resolved model = %s, want scoped first model", got.ID)
	}
}

func TestResolveModelUsesRestoreDecisionOnlyForCurrentFile(t *testing.T) {
	models := []types.Model{
		{ID: "restored", Name: "Restored", Provider: "provider", Api: "openai-completions"},
		{ID: "default", Name: "Default", Provider: "provider", Api: "openai-completions"},
	}
	path := "/sessions/current.jsonl"
	engine := &AgentSessionEngine{
		config:         AgentEngineConfig{CWD: t.TempDir(), AgentDir: t.TempDir()},
		modelSelection: NewModelSelectionState(EngineModelSelection{}),
		modelRegistry:  core.NewModelRegistry(models, []string{"provider"}),
		restoredModel:  &RestoredSessionModel{SessionFile: path, Provider: modelStringPtr("provider"), Model: modelStringPtr("restored")},
		sessionFile:    &path,
	}
	got, err := engine.ResolveModel()
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "restored" {
		t.Fatalf("resolved model = %s, want restored", got.ID)
	}
	engine.sessionFile = modelStringPtr("/sessions/other.jsonl")
	engine.ConfigureStartupScope(StartupScope{ScopedModels: []ScopedModel{{Model: models[1]}}})
	got, err = engine.ResolveModel()
	if err != nil {
		t.Fatal(err)
	}
	if got.ID == "restored" {
		t.Fatalf("stale restore decision selected %s", got.ID)
	}
}

func modelStringPtr(value string) *string { return &value }

func TestEffectiveThinkingDefaultsToMediumAndSessionModelTracksLiveTarget(t *testing.T) {
	model := types.Model{ID: "m", Provider: "provider", Reasoning: true}
	engine := &AgentSessionEngine{
		config:         AgentEngineConfig{CWD: t.TempDir(), AgentDir: t.TempDir()},
		modelSelection: NewModelSelectionState(EngineModelSelection{}),
		modelRegistry:  core.NewModelRegistry([]types.Model{model}, []string{"provider"}),
	}
	if got := engine.EffectiveThinkingLevel(); got != "medium" {
		t.Fatalf("thinking level = %q, want medium", got)
	}
	live := types.Model{ID: "live", Provider: "provider"}
	engine.SetProviderTargetModel(&live)
	got, err := engine.SessionModel()
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "live" {
		t.Fatalf("session model = %q, want live", got.ID)
	}
}

func TestSessionModelUsesLastPluginTarget(t *testing.T) {
	plugin := types.Model{ID: "router", Provider: PluginProvider}
	target := types.Model{ID: "target", Provider: "provider"}
	engine := &AgentSessionEngine{modelSelection: NewModelSelectionState(EngineModelSelection{})}
	engine.SetProviderTargetModel(&plugin)
	if _, err := engine.SessionModel(); err == nil {
		t.Fatal("plugin model without route unexpectedly resolved")
	}
	engine.SetPluginLastTarget(&target)
	got, err := engine.SessionModel()
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != target.ID || got.Provider != target.Provider {
		t.Fatalf("serving model = %+v", got)
	}
}

func TestResolveRequestAuthUsesCreateAPIKeyOverride(t *testing.T) {
	key := "session-key"
	engine := &AgentSessionEngine{modelSelection: NewModelSelectionState(EngineModelSelection{APIKey: &key}), config: AgentEngineConfig{AgentDir: t.TempDir()}}
	resolved := engine.ResolveRequestAuth(types.Model{ID: "m", Provider: "provider"})
	if resolved.APIKey == nil || *resolved.APIKey != key {
		t.Fatalf("resolved API key = %v, want create override", resolved.APIKey)
	}
}

func TestEffectiveThinkingUsesStartupScopeThinking(t *testing.T) {
	model := types.Model{ID: "m", Provider: "provider", Reasoning: true}
	engine := &AgentSessionEngine{
		config:         AgentEngineConfig{CWD: t.TempDir(), AgentDir: t.TempDir()},
		modelSelection: NewModelSelectionState(EngineModelSelection{}),
		modelRegistry:  core.NewModelRegistry([]types.Model{model}, []string{"provider"}),
	}
	level := types.ThinkingHigh
	engine.ConfigureStartupScope(StartupScope{ScopedModels: []ScopedModel{{Model: model, ThinkingLevel: &level}}})
	if got := engine.EffectiveThinkingLevel(); got != "high" {
		t.Fatalf("thinking level = %q, want scoped high", got)
	}
}

func TestRestoreSessionModelKeepsSavedChoiceOutOfExplicitSelection(t *testing.T) {
	models := []types.Model{
		{ID: "restored", Name: "Restored", Provider: "provider", Api: "openai-completions"},
		{ID: "default", Name: "Default", Provider: "provider", Api: "openai-completions"},
	}
	engine := &AgentSessionEngine{
		config:         AgentEngineConfig{CWD: t.TempDir(), AgentDir: t.TempDir()},
		modelSelection: NewModelSelectionState(EngineModelSelection{}),
		modelRegistry:  core.NewModelRegistry(models, []string{"provider"}),
	}
	path := "/sessions/restore.jsonl"
	engine.SetSessionFile(&path)
	model := [2]string{"provider", "restored"}
	engine.RestoreSessionModelWithContext(path, &SavedSessionContext{Model: &model})
	if engine.CurrentSelection().Model != nil {
		t.Fatal("saved model was promoted to an explicit create selection")
	}
	got, err := engine.ResolveModel()
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "restored" {
		t.Fatalf("resolved model = %q, want restored", got.ID)
	}
}

func TestFauxModelFromScriptRegistersModel(t *testing.T) {
	model, err := fauxModelFromScript(`{"modelId":"scripted","responses":["ok"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if model.ID != "scripted" || model.Provider != "faux" {
		t.Fatalf("faux model = %s/%s", model.Provider, model.ID)
	}
}

type recordingAutonomousDriver struct {
	messages int
}

func (d *recordingAutonomousDriver) AccountMessage(_ *core.AutonomousRuntimeState, _, _ uint64, _ bool) {
	d.messages++
}

func (d *recordingAutonomousDriver) AfterTurn(_ context.Context, _ *core.AutonomousRuntimeState, _ string) core.AutonomousFollowUp {
	return core.AutonomousFollowUp{Kind: core.AutonomousInactive}
}

func TestWorkerFauxPromptPersistsAssistantText(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	script := json.RawMessage(`{"engine":"faux","modelId":"daemon-engine-e2e","responses":[{"content":[{"type":"text","text":"hello from faux"}]}]}`)
	config := WorkerConfig{AgentDir: dir, Script: script}
	built, err := workerEngineFromConfig(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(config, built)
	if err := worker.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		worker.Stop()
		if engine, ok := worker.Engine.(*AgentSessionEngine); ok {
			engine.Close()
			if handles := engine.BuiltHandles(); handles != nil && handles.Session != nil && handles.Session.Provisioner != nil {
				handles.Session.Provisioner.KillAndWait()
			}
		}
	}()
	created := worker.HandleCreate(context.Background(), json.RawMessage(`{"cwd":"`+dir+`"}`))
	if !created.Success {
		t.Fatalf("create session: %+v", created)
	}
	driver := &recordingAutonomousDriver{}
	worker.Engine.(*AgentSessionEngine).SetAutonomousDriver(driver)
	prompt := worker.HandlePrompt(json.RawMessage(`{"message":"test prompt"}`), true)
	if !prompt.Success {
		if prompt.Error != nil {
			t.Fatalf("prompt session: %s", *prompt.Error)
		}
		t.Fatalf("prompt session: %+v", prompt)
	}
	if driver.messages != 1 {
		t.Fatalf("autonomous accounting received %d assistant messages, want 1", driver.messages)
	}
	messages := worker.HandleGetMessages(json.RawMessage(`{}`))
	if !messages.Success {
		t.Fatalf("get messages: %+v", messages)
	}
	messageBytes, err := json.Marshal(messages.Data.(map[string]any)["messages"])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(messageBytes), "test prompt") || !strings.Contains(string(messageBytes), "hello from faux") {
		t.Fatalf("prompt/assistant text missing from get_messages: %s", messageBytes)
	}
	sessionFile := worker.Snapshot().Store.Path
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	lines, _, err := transcripts.Lines(context.Background(), sessionFile, 0)
	if err != nil {
		t.Fatal(err)
	}
	transcript := strings.Join(lines, "\n")
	if !strings.Contains(string(transcript), "test prompt") || !strings.Contains(string(transcript), "hello from faux") {
		t.Fatalf("prompt/assistant text missing from session file: %s", transcript)
	}
}

func TestWorkerFauxToolResultGetMessagesHasOneCorrectWireMessage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", home)
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", filepath.Join(home, "agent"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("UV_CACHE_DIR", filepath.Join(home, ".cache", "uv"))
	dir := t.TempDir()
	workingDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEEHIVE_PACKAGE_DIR", filepath.Clean(filepath.Join(workingDir, "../..")))
	script := json.RawMessage(`{"engine":"faux","modelId":"daemon-engine-tool-result-e2e","responses":[{"content":[{"type":"toolCall","id":"t1","name":"python_repl","arguments":{"code":"print(6*7)"}}],"stopReason":"toolUse"},"done"]}`)
	config := WorkerConfig{AgentDir: dir, Script: script}
	built, err := workerEngineFromConfig(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(config, built)
	if err := worker.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		worker.Stop()
		if engine, ok := worker.Engine.(*AgentSessionEngine); ok {
			engine.Close()
			if err := engine.DisposeKernel(context.Background()); err != nil {
				t.Errorf("dispose test kernel: %v", err)
			}
		}
	})
	created := worker.HandleCreate(context.Background(), json.RawMessage(`{"cwd":"`+dir+`"}`))
	if !created.Success {
		t.Fatalf("create session: %+v", created)
	}
	prompt := worker.HandlePrompt(json.RawMessage(`{"message":"run it"}`), true)
	if !prompt.Success {
		if prompt.Error != nil {
			t.Fatalf("prompt session: %s", *prompt.Error)
		}
		t.Fatalf("prompt session: %+v", prompt)
	}
	response := worker.HandleGetMessages(json.RawMessage(`{}`))
	if !response.Success {
		t.Fatalf("get messages: %+v", response)
	}
	messages, err := json.Marshal(response.Data.(map[string]any)["messages"])
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(messages, &rows); err != nil {
		t.Fatal(err)
	}
	toolResults := make([]map[string]any, 0, 1)
	for _, row := range rows {
		if row["role"] == "toolResult" {
			toolResults = append(toolResults, row)
		}
	}
	if len(toolResults) != 1 {
		t.Fatalf("get_messages toolResult count = %d, want 1; exact response: %s", len(toolResults), messages)
	}
	got := map[string]any{
		"role": toolResults[0]["role"], "toolCallId": toolResults[0]["toolCallId"],
		"toolName": toolResults[0]["toolName"], "content": toolResults[0]["content"],
		"isError": toolResults[0]["isError"],
	}
	gotBytes, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"content":[{"text":"42\n","type":"text"}],"isError":false,"role":"toolResult","toolCallId":"t1","toolName":"python_repl"}`
	if string(gotBytes) != want {
		t.Fatalf("get_messages toolResult = %s, want %s; exact response: %s", gotBytes, want, messages)
	}

	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	lines, _, err := transcripts.Lines(context.Background(), worker.Snapshot().Store.Path, 0)
	if err != nil {
		t.Fatal(err)
	}
	transcript := strings.Join(lines, "\n")
	fileToolResults := make([]map[string]any, 0, 1)
	for _, line := range strings.Split(strings.TrimSpace(string(transcript)), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		if entry["type"] != "message" {
			continue
		}
		message, ok := entry["message"].(map[string]any)
		if ok && message["role"] == "toolResult" {
			fileToolResults = append(fileToolResults, message)
		}
	}
	if len(fileToolResults) != 1 {
		t.Fatalf("session JSONL toolResult count = %d, want 1; transcript: %s", len(fileToolResults), transcript)
	}
	fileContent, err := json.Marshal(fileToolResults[0]["content"])
	if err != nil {
		t.Fatal(err)
	}
	if string(fileContent) != `[{"text":"42\n","type":"text"}]` {
		t.Fatalf("session JSONL toolResult content = %s, want plain text block", fileContent)
	}
}
