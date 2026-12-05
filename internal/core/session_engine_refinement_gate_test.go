package core

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestWithoutRefinementsFiltersTypedRowsWithoutTouchingQuotedText(t *testing.T) {
	user := agent.User("[harness-digest] this is quoted user content")
	digest := agent.AgentMessage{Role: "custom", Payload: map[string]any{"customType": "harness_digest"}}
	notice := agent.AgentMessage{Role: "custom", Payload: map[string]any{"customType": "refinement_notice"}}
	other := agent.AgentMessage{Role: "custom", Payload: map[string]any{"customType": "other"}}
	got := WithoutRefinements([]agent.AgentMessage{digest, user, notice, other})
	if len(got) != 2 || got[0].Content == nil || string(got[0].Content) != string(user.Content) || got[1].Payload["customType"] != "other" {
		t.Fatalf("filtered messages: %#v", got)
	}
}

func TestWithoutRefinementsClearsCompactionDigestOnly(t *testing.T) {
	original := agent.AgentMessage{Role: "compactionSummary", Content: json.RawMessage(`{"summary":"keep","harnessDigest":"secret","harnessStateFingerprint":"fp"}`)}
	got := WithoutRefinements([]agent.AgentMessage{original})
	if len(got) != 1 {
		t.Fatalf("summary removed: %#v", got)
	}
	var fields map[string]any
	if err := json.Unmarshal(got[0].Content, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["summary"] != "keep" || fields["harnessDigest"] != nil || fields["harnessStateFingerprint"] != nil {
		t.Fatalf("summary content: %#v", fields)
	}
	var before map[string]any
	if err := json.Unmarshal(original.Content, &before); err != nil || before["harnessDigest"] != "secret" {
		t.Fatalf("original message was modified: %#v (%v)", before, err)
	}
}

func TestRefinementGateReadsLiveSettings(t *testing.T) {
	settings := NewSettingsManager(&InMemorySettingsStorage{})
	if !RefinementEnabled(settings) || !(&AgentSession{RefinementSettings: settings}).HarnessRefinementsEnabled() {
		t.Fatal("refinements should default to enabled")
	}
	if err := settings.SetHarnessRefinements(false); err != nil {
		t.Fatal(err)
	}
	if RefinementEnabled(settings) || (&AgentSession{RefinementSettings: settings}).HarnessRefinementsEnabled() {
		t.Fatal("live disable was not observed")
	}
	if err := settings.SetHarnessRefinements(true); err != nil {
		t.Fatal(err)
	}
	converted, err := RefinementConvertToLLM(settings)(context.Background(), []agent.AgentMessage{agent.User("continue")})
	if err != nil || len(converted.Messages) != 1 || converted.Messages[0].RoleName() != "user" {
		t.Fatalf("provider conversion: %#v, %v", converted, err)
	}
}
