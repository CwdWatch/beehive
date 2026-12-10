package cli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/daemon"
	"github.com/csmoke66/beehive/internal/types"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestHeadlessBuildRegistersSemanticEdge(t *testing.T) {
	for _, kind := range []HeadlessEmbeddingKind{HeadlessEmbeddingRoot, HeadlessEmbeddingRPC} {
		dir := t.TempDir()
		t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
		t.Setenv("BEEHIVE_KERNEL_PYTHON", filepath.Join(dir, "unused-python"))
		manager := core.Persisted(dir, filepath.Join(dir, "sessions"))
		t.Setenv("BEEHIVE_SEMANTIC_FIXTURE_KEY", "fixture-key")
		const models = `{"providers":{"openai":{"baseUrl":"https://example.invalid","apiKey":"BEEHIVE_SEMANTIC_FIXTURE_KEY","api":"openai-completions","models":[{"id":"one","name":"Fixture","contextWindow":10000,"maxTokens":1000}]}}}`
		if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0o600); err != nil {
			t.Fatal(err)
		}
		options := &RunOptions{Config: RuntimeConfig{Cwd: dir, AgentDir: dir, Provider: new("openai"), Model: new("one")}}
		headless, err := buildEngine(t.Context(), options, nil, manager, "print", HeadlessEmbedding{Kind: kind})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = headless.Engine.DisposeKernel(context.Background()) })
		rows, _, err := core.ReadSemanticEdgeLedger(filepath.Join(*manager.GetSessionArtifactDir(), core.SemanticEdgesLedgerFilename))
		if err != nil || len(rows) != 1 {
			t.Fatalf("ledger rows = %d, error = %v", len(rows), err)
		}
		data := rows[0]
		var got core.SemanticEdgeLedgerEvent
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if got.Type != "session_registered" || got.SessionID != manager.SessionID() || got.ParentSessionID != nil {
			t.Fatalf("unexpected headless registration: %s", data)
		}
	}
}

func TestAutonomousContinuationUsesTextParts(t *testing.T) {
	row := AutonomousContinuationRow("continue working")
	wire, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Role      string
		Content   json.RawMessage
		Timestamp int64
	}
	if err := json.Unmarshal(wire, &got); err != nil {
		t.Fatal(err)
	}
	if got.Role != "user" || string(got.Content) != `[{"text":"continue working","type":"text"}]` || got.Timestamp <= 0 {
		t.Fatalf("unexpected continuation row: %s", wire)
	}
}

func TestHeadlessAutonomousChargesCacheWrites(t *testing.T) {
	model := agent.Model{ID: "fixture", Provider: "fixture", API: "openai-completions"}
	provider := agent.NewScriptedProvider(model)
	steps := agent.TextTurnSteps(model, "fixture response")
	usage := &steps[len(steps)-1].Event.Message.Usage
	usage.Input, usage.Output, usage.CacheWrite, usage.CacheRead = 2, 3, 7, 13
	provider.PushTurn(agent.ScriptedTurn{Steps: steps})
	loop := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &model}, StreamFn: provider.Stream})
	h := newHeadlessAutonomous(core.CreateAutonomousRuntimeState(&core.AgentAutonomousConfig{Enabled: new(true), MaxTokens: new(uint64(12))}, nil), t.TempDir())
	sub := h.WireAccounting(loop)
	defer sub.Unsubscribe()
	if err := loop.Prompt(t.Context(), agent.AgentPromptInput{Text: new("fixture prompt")}); err != nil {
		t.Fatal(err)
	}
	stateMu, state := h.StateHandle()
	stateMu.Lock()
	snapshot := *state
	stateMu.Unlock()
	if snapshot.TurnsUsed != 1 || snapshot.TokensUsed != 12 {
		t.Fatalf("accounted %d turns and %d tokens, want 1 turn and 12 tokens", snapshot.TurnsUsed, snapshot.TokensUsed)
	}
	if _, continued := h.FollowUp(t.Context(), string(agent.StopReasonStop)); continued {
		t.Fatal("headless autonomous continued after reaching its token budget")
	}
}

func TestAutonomousExitReportsFailedAttemptAndLimitUsage(t *testing.T) {
	h := &HeadlessAutonomous{state: core.AutonomousRuntimeState{
		Enabled: true, TurnsUsed: 12,
		Limits:          core.AutonomousLimits{MaxContinuations: 20, MaxTurns: 10, MaxTokens: 1000},
		Gates:           core.NormalizedGateConfig{Commands: []string{"check"}, MaxRetries: 3},
		GateAttempts:    map[string]uint64{"check": 1},
		LastGateFailure: &core.AgentAutonomousGateFailure{Command: "check", Attempt: 2, ExitText: "exited with code 1"},
	}}
	const want = "Autonomous quality gate still failing after attempt 2/3: exited with code 1; autonomous limit reached: maxTurns reached (12/10)"
	if got := h.ExitStderr(); got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
}

func TestPrintGoalBoundaryReportsActualTurns(t *testing.T) {
	t.Run("stale queued continuation", func(t *testing.T) {
		surface := NewPrintGoalSurface(false, nil)
		surface.queue(core.GoalContextMessage(types.EmptyGoalState(), core.GoalContextContinuation), goalFollowUp)
		engine := &core.SessionEngine{GoalDriver: core.NewGoalDriver()}
		if ran, err := surface.DriveBoundary(context.Background(), engine, newTurnBoundary(false), types.Model{}, nil); ran || err != nil {
			t.Fatalf("discarded a stale continuation: ran=%v, err=%v", ran, err)
		}
	})
	t.Run("backoff wake without queued continuation", func(t *testing.T) {
		dir := t.TempDir()
		synctest.Test(t, func(t *testing.T) {
			model := agent.Model{ID: "test", Provider: "test", API: "openai-completions", ContextWindow: 100000, MaxTokens: 1000}
			provider := agent.NewScriptedProvider(model)
			provider.PushTextTurn("backoff turn ran")
			manager := core.NewSessionManager(dir)
			loop := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &model}, StreamFn: provider.Stream})
			driver := core.NewGoalDriver()
			state, err := driver.Start(manager, "finish the task", nil)
			if err != nil {
				t.Fatal(err)
			}
			emptyTurn := &agent.AssistantMessage{StopReason: agent.StopReasonStop, Timestamp: int64(*state.CreatedAt) + 1}
			if row, err := driver.NextContinuationMessage(manager, emptyTurn, core.TurnUsedTools); row != nil || err != nil || driver.BackoffWakeAt() == nil {
				t.Fatalf("no-progress turn did not arm backoff: row=%v, err=%v", row, err)
			}
			engine := &core.SessionEngine{Session: core.NewAgentSession(loop, manager, nil), GoalDriver: driver, TurnBoundary: core.NewTurnBoundaryRequests()}
			surface := NewPrintGoalSurface(false, nil)
			if ran, err := surface.DriveBoundary(context.Background(), engine, newTurnBoundary(false), types.Model{ContextWindow: 100000}, nil); !ran || err != nil || len(provider.Calls()) != 1 {
				t.Fatalf("backoff wake: ran=%v, err=%v, provider calls=%d", ran, err, len(provider.Calls()))
			}
		})
	})
}

func TestInlineChildCapsAnswerAtSettlement(t *testing.T) {
	prefix := strings.Repeat("x", daemon.AnswerTextMaxChars-3)
	loop := agent.NewAgent(agent.AgentOptions{})
	loop.SetMessages([]agent.AgentMessage{{Assistant: &agent.AssistantMessage{
		Content: []agent.AssistantContent{{Text: &agent.TextContent{Text: prefix + "tail"}}},
	}}})
	child := &InlineChild{
		Engine: &core.SessionEngine{Session: &core.AgentSession{Agent: loop}},
		Node:   &InlineSessionNode{activity: make(chan struct{})},
	}
	settleChild(child, "")
	if got := child.state.AnswerText; got == nil || *got != prefix+"..." {
		t.Fatal("inline settlement did not cap the answer")
	}
}

func TestPrintModeReportsMalformedFauxScriptOnce(t *testing.T) {
	t.Setenv("BEEHIVE_FAUX_SCRIPT", "{")
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stderr
	os.Stderr = writer
	defer func() { os.Stderr = previous }()
	code, runErr := (PrintRuntime{}).Run(RunOptions{AppMode: AppModePrint, Session: SessionOptions{NoSession: true}})
	writer.Close()
	output, err := io.ReadAll(reader)
	reader.Close()
	if err != nil {
		t.Fatal(err)
	}
	if runErr != nil || code != 1 || string(output) != "Error: invalid BEEHIVE_FAUX_SCRIPT: unexpected end of JSON input\n" {
		t.Fatalf("code = %d, error = %v, stderr = %q", code, runErr, output)
	}
}

func TestSelectHeadlessModelUsesAuthenticatedDefaults(t *testing.T) {
	available := []types.Model{{Provider: "other", ID: "first"}, {Provider: "fixture", ID: "selected"}}
	for _, tc := range []struct {
		name, settings, wantModel, wantError string
		provider                             *string
	}{
		{name: "provider flag only", provider: new("Fixture"), wantModel: "selected"},
		{name: "saved ID without provider", settings: `{"defaultModel":"FIXTURE/SELECTED"}`, wantModel: "selected"},
		{name: "unavailable saved ID", settings: `{"defaultProvider":"fixture","defaultModel":"unavailable"}`, wantError: `Configured default model "unavailable" is unavailable. Check settings.json, models.json, and provider authentication.`},
		{name: "removed saved provider", settings: `{"defaultProvider":"google"}`, wantError: `No available models for provider "google". Check models.json and provider authentication.`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			storage := &core.InMemorySettingsStorage{}
			if err := storage.WithLock(core.SettingsScopeGlobal, func(*string) *string { return new(tc.settings) }); err != nil {
				t.Fatal(err)
			}
			settings := core.NewSettingsManager(storage)
			model, err := selectHeadlessModel(&RunOptions{Config: RuntimeConfig{Provider: tc.provider}}, nil, nil, settings, available)
			if tc.wantError != "" {
				if err == nil || err.Error() != tc.wantError {
					t.Fatalf("error = %v, want %q", err, tc.wantError)
				}
			} else if err != nil || model.ID != tc.wantModel {
				t.Fatalf("model = %q (%v), want %q", model.ID, err, tc.wantModel)
			}
		})
	}
}

func TestAgentEventJSONUsesSlimStreamingDelta(t *testing.T) {
	partial := &agent.AssistantMessage{Content: []agent.AssistantContent{{Type: "text", Text: &agent.TextContent{Text: "partial"}}}}
	message := &agent.AgentMessage{Role: "assistant", Assistant: partial}
	event := agent.AgentEvent{
		Kind:           "messageUpdate",
		Message:        message,
		AssistantEvent: &agent.AssistantMessageEvent{Kind: "textDelta", ContentIndex: 0, Delta: "delta", Partial: partial},
	}
	encoded, ok := agentEventJSON(event)
	if !ok {
		t.Fatal("agentEventJSON omitted a text delta")
	}
	var row map[string]json.RawMessage
	if err := json.Unmarshal([]byte(encoded), &row); err != nil {
		t.Fatalf("decode event: %v", err)
	}
	var eventType string
	if err := json.Unmarshal(row["type"], &eventType); err != nil || eventType != "message_update" {
		t.Fatalf("event type = %q, err = %v", eventType, err)
	}
	var delta map[string]json.RawMessage
	if err := json.Unmarshal(row["assistantMessageEvent"], &delta); err != nil {
		t.Fatalf("decode streaming delta: %v", err)
	}
	var deltaType, content string
	if err := json.Unmarshal(delta["type"], &deltaType); err != nil || deltaType != "text_delta" {
		t.Fatalf("delta type = %q, err = %v", deltaType, err)
	}
	if err := json.Unmarshal(delta["delta"], &content); err != nil || content != "delta" {
		t.Fatalf("delta text = %q, err = %v", content, err)
	}
	if _, ok := delta["partial"]; ok {
		t.Fatal("streaming delta contains the redundant partial message")
	}
}

func TestHeadlessPluginRoutingUsesGlobalModelAllowlist(t *testing.T) {
	dir := t.TempDir()
	project := filepath.Join(dir, "project")
	agentDir := filepath.Join(dir, "agent")
	if err := os.MkdirAll(filepath.Join(project, ".beehive"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		filepath.Join(agentDir, "settings.json"):            `{"allowedModels":"invalid"}`,
		filepath.Join(project, ".beehive", "settings.json"): `{"allowedModels":["fixture/blocked"]}`,
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	plugin := filepath.Join(dir, "plugin")
	if err := os.WriteFile(plugin, []byte("#!/usr/bin/python3\nimport sys, json\nrequest = json.loads(sys.stdin.readline())\nprint(json.dumps({'id': request['id'], 'result': {'model': 'fixture/allowed'}}), flush=True)\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEEHIVE_PLUGIN_PYTHON", plugin)
	registry := core.NewModelRegistry([]types.Model{{Provider: "fixture", ID: "allowed"}, {Provider: "fixture", ID: "blocked"}}, []string{"fixture"})
	router := headlessImageModelRouter(t.Context(), &core.ProviderTargetSlot{}, &core.ProviderTargetSlot{}, project, agentDir, types.Model{Provider: core.PluginProvider, ID: "router"}, registry, core.CreateSettingsManager(project, agentDir))
	_, err := router.Decide(false, "off")
	if err == nil || !strings.Contains(err.Error(), "not an available model") {
		t.Fatalf("expected refusal for unreadable global allowlist, got %v", err)
	}
}

func TestAgentEventJSONDoesNotEscapeHTMLText(t *testing.T) {
	event := agent.AgentEvent{Kind: "toolExecutionStart", ToolCallID: "id", ToolName: "tool", Args: map[string]any{"text": "<a>&"}}
	got, ok := agentEventJSON(event)
	if !ok || !strings.Contains(got, `"text":"<a>&"`) {
		t.Fatalf("event = %q, ok = %v; want literal HTML characters", got, ok)
	}
}
