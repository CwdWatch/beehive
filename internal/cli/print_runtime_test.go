package cli

import (
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/daemon"
	"github.com/csmoke66/beehive/internal/types"

	"github.com/csmoke66/beehive/internal/agent"
)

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
