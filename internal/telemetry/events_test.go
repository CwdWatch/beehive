package telemetry

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestZeroEventPropertiesSerializeAsObject(t *testing.T) {
	data, err := json.Marshal(TelemetryEvent{Name: "test"})
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Properties json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if string(decoded.Properties) != "{}" {
		t.Fatalf("properties = %s, want {}", decoded.Properties)
	}
}

func TestNewEventNilPropertiesSerializeAsObject(t *testing.T) {
	event := NewEvent("test", nil)
	data, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Properties json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if string(decoded.Properties) != "{}" {
		t.Fatalf("properties = %s, want {}", decoded.Properties)
	}
}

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

func TestOnboardingMetadataAndPrivacyOnFileWire(t *testing.T) {
	dir := t.TempDir()
	config := NewTelemetryClientConfig("fixture-install")
	config.Sinks = []TelemetrySink{NewFileSink(dir)}
	client := NewTelemetryClient(config)
	duration := uint64(25)
	auth, reason, scope := "oauth", "first_setup", "system_work"
	(OnboardingStage{OnboardingID: "01234567-89ab-cdef-0123-456789abcdef", Stage: "entry", Outcome: "initiated", DurationMS: &duration, AuthCategory: &auth, EntryReason: &reason, TimingScope: &scope}).Track(client)
	client.Track("onboarding stage", Properties{"stage": "private stage", "outcome": "completed", "prompt": "private text"})
	if err := client.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, err := os.Open(filepath.Join(dir, telemetryFileName))
	if err != nil {
		t.Fatal(err)
	}
	defer data.Close()
	decoder := json.NewDecoder(data)
	var first, second struct {
		Name       string         `json:"name"`
		DistinctID string         `json:"distinct_id"`
		Properties map[string]any `json:"properties"`
	}
	if err := decoder.Decode(&first); err != nil {
		t.Fatal(err)
	}
	if err := decoder.Decode(&second); err != nil {
		t.Fatal(err)
	}
	wantFirst := map[string]any{"onboarding_id": "01234567-89ab-cdef-0123-456789abcdef", "stage": "entry", "outcome": "initiated", "duration_ms": float64(25), "auth_category": "oauth", "entry_reason": "first_setup", "timing_scope": "system_work"}
	wantSecond := map[string]any{"stage": "unknown", "outcome": "completed"}
	if first.Name != "onboarding stage" || first.DistinctID != "fixture-install" || !reflect.DeepEqual(first.Properties, wantFirst) || !reflect.DeepEqual(second.Properties, wantSecond) {
		t.Fatalf("unexpected wire events: %#v %#v", first, second)
	}
}
