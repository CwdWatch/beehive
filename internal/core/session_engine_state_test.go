package core

import (
	"encoding/json"
	"testing"
)

func TestTelemetrySwitchPrecedence(t *testing.T) {
	setting := false
	t.Setenv("BEEHIVE_TELEMETRY", "1")
	if got := ResolveTelemetrySwitch(&setting); !got.Enabled() || got.Reason() != "forced on by BEEHIVE_TELEMETRY=1" {
		t.Fatalf("explicit override: %#v", got)
	}
	t.Setenv("DO_NOT_TRACK", "1")
	if got := ResolveTelemetrySwitch(&setting); got.Enabled() || got.Reason() != "forced off by DO_NOT_TRACK" {
		t.Fatalf("privacy override: %#v", got)
	}
}
func TestCompactionBudgets(t *testing.T) {
	if HistorySummaryCompletionBudget(4) != 3 || TurnPrefixSummaryCompletionBudget(5) != 2 {
		t.Fatal("summary completion budgets must floor at 80% and 50%")
	}
}
func TestReleaseDirectiveValidation(t *testing.T) {
	raw := json.RawMessage(`"all"`)
	if got := ParseReleaseToolOutputs(raw, "python", false); got == nil || got.Kind != ReleaseToolOutputsAll {
		t.Fatal("all should be accepted")
	}
	if ParseReleaseToolOutputs(raw, "python", true) != nil || ParseReleaseToolOutputs(raw, "bash", false) != nil {
		t.Fatal("errors and non-python calls cannot release results")
	}
	raw = json.RawMessage(`[]`)
	if ParseReleaseToolOutputs(raw, "python", false) != nil {
		t.Fatal("empty explicit IDs are invalid")
	}
}
func TestFactoryActivityValidation(t *testing.T) {
	spec := " spec "
	if _, err := ParseFactoryActivityRequest("run", nil, &spec, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseFactoryActivityRequest("run", nil, nil, nil); err == nil {
		t.Fatal("run must identify spec")
	}
	timeout := uint64(60001)
	if _, err := ParseFactoryActivityRequest("watch", strPtr("r"), nil, &timeout); err == nil {
		t.Fatal("timeout cap must be enforced")
	}
}
func strPtr(s string) *string { return &s }

func TestCustomMessageMailboxDrainPreservesOrderAndResets(t *testing.T) {
	mailbox := &CustomMessageMailbox{}
	mailbox.Append(CustomMessage{CustomType: "first"})
	mailbox.AppendMany([]CustomMessage{{CustomType: "second"}, {CustomType: "third"}})
	got := mailbox.Drain()
	if len(got) != 3 || got[0].CustomType != "first" || got[1].CustomType != "second" || got[2].CustomType != "third" {
		t.Fatalf("drained order = %#v", got)
	}
	if got := mailbox.Drain(); len(got) != 0 {
		t.Fatalf("mailbox should be empty after drain: %#v", got)
	}
}
