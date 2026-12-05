package telemetry

import (
	"context"
	"testing"
)

func TestToolCategoryFromToolNameUsesASCIIFirstSeparator(t *testing.T) {
	tests := []struct {
		name string
		want ToolCategory
	}{
		{"BASH:extra_under", ToolCategoryBash},
		{"python_repl", ToolCategoryIpython},
		{"_bash", ToolCategoryUnknown},
		{":mcp", ToolCategoryUnknown},
		{"read::extra", ToolCategoryRead},
		{"ÄDIT", ToolCategoryCustom},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ToolCategoryFromToolName(tt.name); got != tt.want {
				t.Fatalf("ToolCategoryFromToolName(%q) = %v, want %v", tt.name, got, tt.want)
			}
		})
	}
}

func TestWebCredentialFlowFinishedTracksEvent(t *testing.T) {
	sink := NewMockSink()
	config := NewTelemetryClientConfig("test-install")
	config.Sinks = []TelemetrySink{sink}
	client := NewTelemetryClient(config)

	(WebCredentialFlowFinished{Flow: "mcp_login", Outcome: "cancelled"}).Track(client)
	if err := client.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	events := sink.Events()
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1", len(events))
	}
	event := events[0]
	if event.Name != "web credential flow finished" {
		t.Fatalf("event name = %q", event.Name)
	}
	for key, want := range map[string]string{"flow": "mcp_login", "outcome": "cancelled"} {
		got, ok := event.Properties.Get(key)
		if !ok || got != want {
			t.Errorf("property %q = %v, want %q", key, got, want)
		}
	}
}
