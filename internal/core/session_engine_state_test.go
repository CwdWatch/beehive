package core

import (
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestTelemetrySwitchPrecedence(t *testing.T) {
	t.Setenv("DO_NOT_TRACK", "")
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
	if got := ParseReleaseToolOutputs(raw, "python_repl", false); got == nil || got.Kind != ReleaseToolOutputsAll {
		t.Fatal("all should be accepted")
	}
	if ParseReleaseToolOutputs(raw, "python_repl", true) != nil || ParseReleaseToolOutputs(raw, "bash", false) != nil {
		t.Fatal("errors and non-python calls cannot release results")
	}
	raw = json.RawMessage(`[]`)
	if ParseReleaseToolOutputs(raw, "python_repl", false) != nil {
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

func TestBashNoticeHandlersSteerAndWithdrawCompletion(t *testing.T) {
	a := agent.NewAgent(agent.AgentOptions{})
	slot := &BashNoticeAgentSlot{}
	slot.Bind(a)
	var wakes atomic.Int32
	handlers := &HostRequestHandlers{}
	RegisterInProcessKernelNoticeHandlers(func() { wakes.Add(1) }, slot, handlers)
	completed, ok := handlers.Get(BASH_COMPLETED_REQUEST_TYPE)
	if !ok {
		t.Fatal("missing completion handler")
	}
	if _, err := completed(HostRequestPayload{Data: json.RawMessage(`{"pid":7,"command":"echo ok","exitCode":0}`)}); err != nil {
		t.Fatal(err)
	}
	if got := a.SteeringPreviews(); len(got) != 1 {
		t.Fatalf("completion previews = %#v", got)
	}
	consumed, ok := handlers.Get("bash.consumed")
	if !ok {
		t.Fatal("missing consumed handler")
	}
	if _, err := consumed(HostRequestPayload{Data: json.RawMessage(`{"pid":7,"command":"echo ok"}`)}); err != nil {
		t.Fatal(err)
	}
	if got := a.SteeringPreviews(); len(got) != 0 {
		t.Fatalf("consumed notice remains queued: %#v", got)
	}
	if wakes.Load() != 1 {
		t.Fatalf("wake count = %d", wakes.Load())
	}
}

func TestBashNoticeHostValidationAndFactoryProgress(t *testing.T) {
	var got KernelNotice
	handlers := &HostRequestHandlers{}
	RegisterKernelNoticeHostHandlers(func(n KernelNotice) { got = n }, func(BashConsumedNotice) {}, handlers)
	factory, ok := handlers.Get("factory.progress")
	if !ok {
		t.Fatal("missing factory progress handler")
	}
	if _, err := factory(HostRequestPayload{Data: json.RawMessage(`{"run_id":"run 1","kind":"node_started","node":"step-1","detail":"started"}`)}); err != nil {
		t.Fatal(err)
	}
	if got.PreviewLabel != FACTORY_PROGRESS_PREVIEW_LABEL || got.Row.CustomType != FACTORY_PROGRESS_NOTICE_CUSTOM_TYPE {
		t.Fatalf("factory notice = %#v", got)
	}
	completed, _ := handlers.Get(BASH_COMPLETED_REQUEST_TYPE)
	if _, err := completed(HostRequestPayload{Data: json.RawMessage(`{"pid":0,"command":"x","exitCode":0}`)}); err == nil {
		t.Fatal("zero pid accepted")
	}
	if _, err := completed(HostRequestPayload{Data: json.RawMessage(`{"pid":1,"command":"x","exitCode":1.5}`)}); err == nil {
		t.Fatal("non-integer exit code accepted")
	}
}

func TestKernelNoticeJSONCodec(t *testing.T) {
	command := "echo <&> \u2028 \\u2028"
	row := CreateAsyncBashCompletionMessage(1, command, 0, 42)
	want := "[bash-done pid:1 exit:0]\n\nCommand: \"echo <&> \u2028 \\\\u2028\""
	if row.Content.Text != want {
		t.Fatalf("content = %q, want %q", row.Content.Text, want)
	}
	for _, data := range []string{
		`{"pid":1,"command":"x","exitCode":null}`,
		`{"PID":1,"command":"x","exitCode":0}`,
		`{"pid":1,"command":"x","ExitCode":0}`,
	} {
		if _, err := validateBashCompletion(json.RawMessage(data)); err == nil {
			t.Errorf("accepted %s", data)
		}
	}
	if _, err := validateFactoryProgress(json.RawMessage(`{"RUN_ID":"x","kind":"x","detail":"x"}`)); err == nil {
		t.Error("accepted case-insensitive factory field")
	}
}

func TestFindCutPointKeepsNewestValidBoundary(t *testing.T) {
	decode := func(raw string) FileEntry {
		var entry FileEntry
		if err := json.Unmarshal([]byte(raw), &entry); err != nil {
			t.Fatal(err)
		}
		return entry
	}
	entries := []FileEntry{decode(`{"type":"session","id":"s"}`), decode(`{"type":"message","id":"u1","message":{"role":"user","content":"text","timestamp":0}}`), decode(`{"type":"message","id":"tool","message":{"role":"toolResult","content":"text","timestamp":0}}`), decode(`{"type":"message","id":"a1","message":{"role":"assistant","content":[],"timestamp":0}}`), decode(`{"type":"message","id":"u2","message":{"role":"user","content":"text","timestamp":0}}`)}
	got := FindValidCutPoints(entries, 1, len(entries))
	want := []int{1, 3, 4}
	if len(got) != len(want) {
		t.Fatalf("valid cut points = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("valid cut points = %v, want %v", got, want)
		}
	}
	cut := FindCutPoint(entries, 1, len(entries), 0)
	if cut.FirstKeptEntryIndex != 4 || cut.IsSplitTurn || cut.TurnStartIndex != nil {
		t.Fatalf("cut = %#v, want newest user boundary", cut)
	}
}

func TestEstimateContextTokensUsesLatestAssistantUsage(t *testing.T) {
	messages := []AgentMessage{{Role: "assistant", Assistant: &agent.AssistantMessage{Usage: agent.Usage{Input: 80, TotalTokens: 100}}}, {Role: "user", Content: json.RawMessage(`"abcd"`)}}
	trailing := estimateProjectedTokens(messages[1])
	got := EstimateContextTokens(messages)
	if got.Tokens != 100+trailing || got.LastUsageIndex == nil || *got.LastUsageIndex != 0 {
		t.Fatalf("estimate = %#v, want tokens %d anchored at 0", got, 100+trailing)
	}
}
