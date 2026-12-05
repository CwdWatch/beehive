package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

func TestRunAgentLoopEmitsRunStartOnce(t *testing.T) {
	final := AssistantMessage{Content: []AssistantContent{{Type: "text", Text: &TextContent{Text: "done"}}}, StopReason: StopReasonStop}
	provider := NewScriptedProvider(Model{ID: "model", API: "api", Provider: "provider"})
	provider.PushTurn(ScriptedTurn{Kind: ScriptedEvents, Steps: []ScriptStep{{Event: &AssistantMessageEvent{Kind: "done", Reason: final.StopReason, Message: &final}}}})
	config := NewAgentLoopConfig(provider.model, DefaultConvertToLlm())
	var kinds []string
	emit := func(event AgentEvent) error { kinds = append(kinds, event.Kind); return nil }
	if _, err := RunAgentLoop(context.Background(), []AgentMessage{User("go")}, AgentContext{}, &config, emit, nil, provider.Stream); err != nil {
		t.Fatal(err)
	}
	want := []string{"agentStart", "turnStart", "messageStart", "messageEnd", "messageStart", "messageEnd", "turnEnd", "agentEnd"}
	if !reflect.DeepEqual(kinds, want) {
		t.Fatalf("events = %v, want %v", kinds, want)
	}
}

func TestCustomAgentMessageWireShapeIsFlat(t *testing.T) {
	body := `{"customType":"harness_digest","content":"digest","display":false,"timestamp":7}`
	message := AgentMessage{Role: "custom", Content: json.RawMessage(body), Timestamp: 7}
	encoded, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	var got, want map[string]any
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal([]byte(`{"role":"custom","customType":"harness_digest","content":"digest","display":false,"timestamp":7}`), &want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("wire = %v, want %v", got, want)
	}
	var decoded AgentMessage
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	again, err := json.Marshal(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(encoded) {
		t.Fatalf("round trip = %s, want %s", again, encoded)
	}
}

func TestAssistantDiagnosticsKeepPresence(t *testing.T) {
	for _, tc := range []struct {
		diagnostics []AssistantMessageDiagnostic
		want        bool
	}{{nil, false}, {[]AssistantMessageDiagnostic{}, true}} {
		encoded, err := json.Marshal(AssistantMessage{Diagnostics: tc.diagnostics})
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(encoded, &fields); err != nil {
			t.Fatal(err)
		}
		if _, got := fields["diagnostics"]; got != tc.want {
			t.Fatalf("diagnostics %#v encoded as %s", tc.diagnostics, encoded)
		}
	}
}
