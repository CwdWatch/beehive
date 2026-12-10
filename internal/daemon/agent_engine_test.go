package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestClosedEngineDoesNotStartNewPluginHosts(t *testing.T) {
	engine := &AgentSessionEngine{}
	engine.SetCoreSessionFactory(nil, func(context.Context, types.Model) (any, error) {
		t.Fatal("closed engine started constructing a core session")
		return nil, nil
	})
	engine.Close()
	if err := engine.EnsureCoreSessionAsync(context.Background(), types.Model{}); err == nil {
		t.Fatal("closed engine accepted a core session build")
	}
	if host, err := engine.pluginHostInstance(); host != nil || err == nil {
		t.Fatal("closed engine allowed a routing plugin host")
	}
}

func TestManualCompactionBuildsColdSession(t *testing.T) {
	engine := &AgentSessionEngine{}
	model := types.Model{Provider: "fixture", ID: "cold"}
	engine.SetCoreSessionFactory(nil, func(_ context.Context, got types.Model) (any, error) {
		if got.ID != model.ID || got.Provider != model.Provider {
			t.Fatalf("unexpected model: %+v", got)
		}
		return nil, errors.New("fixture build failed")
	})
	outcome, err := engine.RunCompaction(context.Background(), CompactionRequest{Model: &model})
	if err != nil || outcome.Kind != "failed" || !strings.Contains(outcome.Error, "fixture build failed") {
		t.Fatalf("outcome = %+v, error = %v", outcome, err)
	}
}

func TestAgentEventValueSerializesAssistantMessage(t *testing.T) {
	message := agent.AgentMessage{Assistant: &agent.AssistantMessage{API: "test", Provider: "test", Model: "m", StopReason: agent.StopReasonStop}}
	event, ok, err := agentEventValue(agent.AgentEvent{Kind: "messageStart", Message: &message})
	if err != nil {
		t.Fatal(err)
	}
	if !ok || event.Type != "message_start" {
		t.Fatalf("event=(%+v,%v)", event, ok)
	}
	var payload struct {
		Message map[string]any `json:"message"`
	}
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Message["role"] != "assistant" || payload.Message["model"] != "m" {
		t.Fatalf("message=%v", payload.Message)
	}
}

func TestMissingCredentialMessageIncludesProviderHelp(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	message := engine.MissingCredentialMessage(types.Model{Provider: "provider"})
	if message == nil || !strings.Contains(*message, "No API key found for provider.") || !strings.Contains(*message, "providers.md") {
		t.Fatalf("message=%v", message)
	}
}

func TestOverflowRecoveryAllowsOnlyOneRetry(t *testing.T) {
	var guard OverflowRecoveryGuard
	if got := guard.Begin(true); got != OverflowRetryTurn {
		t.Fatalf("first attempt=%v", got)
	}
	if got := guard.Begin(true); got != OverflowFinished {
		t.Fatalf("second attempt=%v", got)
	}
	if got := guard.Begin(true); got != OverflowNotApplicable {
		t.Fatalf("third attempt=%v", got)
	}
	guard.Reset()
	if got := guard.Begin(false); got != OverflowNotApplicable {
		t.Fatalf("non-overflow=%v", got)
	}
}

func TestCompactionUnsuccessfulWireOmissions(t *testing.T) {
	_, event := UnsuccessfulCompactionEvents(CompactionThreshold, CompactionCancelled, "ignored", nil)
	if event["aborted"] != true {
		t.Fatalf("aborted event: %#v", event)
	}
	if _, ok := event["errorMessage"]; ok {
		t.Fatalf("cancel included an error: %#v", event)
	}
	if _, ok := event["errorSeverity"]; ok {
		t.Fatalf("cancel included severity: %#v", event)
	}
	instructions := "summarize decisions"
	_, event = UnsuccessfulCompactionEvents(CompactionOverflow, CompactionFailed, "failed", &instructions)
	if event["customInstructions"] != instructions {
		t.Fatalf("custom instructions omitted: %#v", event)
	}
	b, err := json.Marshal(CompactionStartEvent("requested", nil))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"reason":"requested","type":"compaction_start"}` {
		t.Fatalf("wire=%s", b)
	}
}

func TestCompactionResultValueIncludesStoredDetails(t *testing.T) {
	result, err := CompactionResultValue(json.RawMessage(`{"summary":"s","firstKeptEntryId":"entry-1","tokensBefore":42}`), json.RawMessage(`{"details":{"oldestKeptEntryId":"entry-1"}}`))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(result, &got); err != nil {
		t.Fatal(err)
	}
	if got["summary"] != "s" || got["tokensBefore"] != float64(42) || got["details"].(map[string]any)["oldestKeptEntryId"] != "entry-1" {
		t.Fatalf("result=%s", result)
	}
}

func TestGoalContinuationWaitsForAllSettledGates(t *testing.T) {
	var gate GoalContinuationGate
	var admitted []GoalTurnEndWork
	gate.SetCallbacks(func(w GoalTurnEndWork) error { admitted = append(admitted, w); return nil }, nil)
	gate.UpdateWork(false, 1, 0)
	if delivered, err := gate.Deliver(GoalTurnEndWork{Text: "continue"}); err != nil || delivered {
		t.Fatal("admitted with child active")
	}
	gate.UpdateWork(false, 0, 0)
	if delivered, err := gate.RetryHeld(); err != nil || !delivered || len(admitted) != 1 {
		t.Fatalf("held item was not admitted: %#v", admitted)
	}
}

func TestTerminalCompactionJournalIsJSONLAndConsumable(t *testing.T) {
	path := t.TempDir() + "/terminal.jsonl"
	j, err := OpenTerminalCompactionJournal(testJournalHome(t), path)
	if err != nil {
		t.Fatal(err)
	}
	record := TerminalCompactionRecord{ActiveSessionID: "active-1", Reason: "threshold"}
	if err := j.Declare(record); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenTerminalCompactionJournal(testJournalHome(t), path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got, ok := reopened.Pending("active-1"); !ok || got.Reason != "threshold" {
		t.Fatalf("pending=(%+v,%v)", got, ok)
	}
	if err := reopened.Consume("active-1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := reopened.Pending("active-1"); ok {
		t.Fatal("consumed declaration remained pending")
	}
}

func TestSessionEngineTurnHooksForwardLifecycleSignals(t *testing.T) {
	engine, err := NewAgentSessionEngine(AgentEngineConfig{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	engine.SetTurnLifecycleHooks(func() { got = append(got, "start") }, func() { got = append(got, "done") }, func(id string) { got = append(got, "reply:"+id) })
	engine.OnTurnStart()
	engine.MarkChildReply("child-1")
	engine.OnTurnDone()
	want := []string{"start", "reply:child-1", "done"}
	if len(got) != len(want) {
		t.Fatalf("signals=%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("signals=%v", got)
		}
	}
}

func TestGoalContinuationWaitsForChildReplyAfterRunSettles(t *testing.T) {
	var gate GoalContinuationGate
	var admitted []GoalTurnEndWork
	gate.SetCallbacks(func(work GoalTurnEndWork) error { admitted = append(admitted, work); return nil }, nil)
	gate.UpdateWork(false, 0, 0)
	gate.UpdateAwaitingChildReplies(1)
	if delivered, err := gate.Deliver(GoalTurnEndWork{Text: "continue"}); err != nil || delivered {
		t.Fatal("admitted while child still owed a reply")
	}
	gate.UpdateAwaitingChildReplies(0)
	if delivered, err := gate.RetryHeld(); err != nil || !delivered || len(admitted) != 1 {
		t.Fatalf("held item was not admitted after child reply: %#v", admitted)
	}
}

func TestCanPassivateWorkerWaitsForActiveWorkflow(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	host := NewSupervisorChildSessions(nil, "", "", "")
	_, finish, err := host.registerWorkflow(context.Background(), "active")
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	engine.children = host
	if len(host.List()) != 0 {
		t.Fatal("workflow unexpectedly registered as an RLM child")
	}
	if engine.CanPassivateWorker() {
		t.Fatal("worker passivated with an active workflow and no child or bash work")
	}
}

func TestArtifactReferenceUsesRelativeLogicalPath(t *testing.T) {
	ref := ArtifactReference("session-1", "/work/project", "image", "/work/project/tmp/plot.png")
	if ref == nil {
		t.Fatal("missing artifact reference")
	}
	if ref["logicalPath"] != "tmp/plot.png" || ref["relativePath"] != "tmp/plot.png" {
		t.Fatalf("reference=%v", ref)
	}
	if got := LogicalArtifactPath("/work/project", "<stdout>"); got != "<stdout>" {
		t.Fatalf("synthetic path=%q", got)
	}
}

func TestChildTurnReplyTrackingResetsBetweenTurns(t *testing.T) {
	e := &AgentSessionEngine{}
	e.beginChildTurn()
	e.noteParentMessage()
	if e.childTurnNeedsNotice() {
		t.Fatal("turn with parent message requested a notice")
	}
	e.beginChildTurn()
	if !e.childTurnNeedsNotice() {
		t.Fatal("later turn without a reply needs a notice")
	}
}
