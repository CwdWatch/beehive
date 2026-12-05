package core

import (
	"context"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	telemetryclient "github.com/csmoke66/beehive/internal/telemetry"
)

func TestSessionTelemetryReportsStartRunAndEnd(t *testing.T) {
	sink := telemetryclient.NewMockSink()
	config := telemetryclient.NewTelemetryClientConfig("install")
	config.Sinks = []telemetryclient.TelemetrySink{sink}
	client := telemetryclient.NewTelemetryClient(config)
	mode := "print"
	clock := uint64(1000)
	telemetry := InstallSessionTelemetry(agent.NewAgent(agent.AgentOptions{}), &TelemetryWiring{Client: client, ExecutionMode: &mode, Now: func() uint64 { return clock }}, &SkillCounts{SkillCount: 2}, nil)
	assistant := agent.AgentMessage{Role: "assistant", Assistant: &agent.AssistantMessage{Provider: "anthropic", Model: "claude-x", StopReason: agent.StopReasonStop, Usage: agent.Usage{Input: 5, Output: 2, TotalTokens: 7}}}
	for _, event := range []agent.AgentEvent{
		{Kind: "agentStart"},
		{Kind: "messageStart", Message: &agent.AgentMessage{Role: "user"}},
		{Kind: "turnStart"},
		{Kind: "messageEnd", Message: &assistant},
		{Kind: "agentEnd"},
	} {
		clock += 10
		telemetry.handleEvent(event)
	}
	if err := telemetry.End(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, want := sink.EventNames(), []string{"agent started", "agent run completed", "agent session ended"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	run := sink.Events()[1].Properties
	got := map[string]any{"outcome": run["outcome"], "trigger": run["trigger"], "duration_ms": run["duration_ms"], "input_tokens": run["input_tokens"]}
	want := map[string]any{"outcome": "success", "trigger": "prompt", "duration_ms": uint64(40), "input_tokens": uint64(5)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("run = %#v, want %#v", got, want)
	}
}
