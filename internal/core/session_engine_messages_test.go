package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestProviderRetryOutcomeIsDisplayOnlyAndFilteredFromContext(t *testing.T) {
	row := CreateProviderRetryOutcomeMessage(false, 2, "timeout")
	if got, want := row.Content.Text, "⚠ Error: Retry failed after 2 attempts: timeout"; got != want {
		t.Fatalf("content = %q, want %q", got, want)
	}
	var details map[string]any
	if err := json.Unmarshal(row.Details, &details); err != nil {
		t.Fatal(err)
	}
	if details["success"] != false || details["attempts"] != float64(2) || details["finalError"] != "timeout" {
		t.Fatalf("details = %#v", details)
	}
	message, ok := SessionMessageToLoop(SessionAgentMessage{Custom: row})
	if !ok {
		t.Fatal("retry row did not convert to loop message")
	}
	convert := RefinementConvertToLLM(nil)
	providerMessages, err := convert(context.Background(), []agent.AgentMessage{message, agent.User("keep me")})
	if err != nil {
		t.Fatal(err)
	}
	if len(providerMessages.Messages) != 1 || providerMessages.Messages[0].RoleName() != "user" {
		t.Fatalf("provider messages = %#v", providerMessages.Messages)
	}
}

func TestHeartbeatPromptMessageShape(t *testing.T) {
	next := "2026-12-06T00:00:00Z"
	job := AgentCronJob{
		ID: "job-1", Status: JobStatus("active"), Prompt: "check now", RunCount: 3,
		Schedule: AgentCronSchedule{Expression: "0 5 * * *"}, NextRunAt: &next,
	}
	row := CreateHeartbeatPromptMessage(job, 77)
	if row.CustomType != HEARTBEAT_PROMPT_CUSTOM_TYPE || row.Timestamp != 77 || !row.Display {
		t.Fatalf("row = %#v", row)
	}
	if got, want := row.Content.Text, "[heartbeat: 0 5 * * * run#3]\n\ncheck now"; got != want {
		t.Fatalf("content = %q, want %q", got, want)
	}
	var details map[string]any
	if err := json.Unmarshal(row.Details, &details); err != nil {
		t.Fatal(err)
	}
	if details["jobId"] != "job-1" || details["schedule"] != "0 5 * * *" || details["status"] != "active" || details["runCount"] != float64(3) || details["nextRunAt"] != next {
		t.Fatalf("details = %#v", details)
	}
	if _, exists := details["lastRunAt"]; exists {
		t.Fatalf("undefined lastRunAt should be omitted: %#v", details)
	}
}

func TestBashExecutionToTextFencesOutputAndReportsStatus(t *testing.T) {
	code := int64(7)
	path := "/tmp/full-output"
	got := BashExecutionToText(types.BashExecutionMessage{
		Command: "printf `", Output: "value ```", ExitCode: &code, Truncated: true, FullOutputPath: &path,
	})
	for _, want := range []string{"Ran `printf `", "````\nvalue ```\n````", "Command exited with code 7", "[Output truncated. Full output: /tmp/full-output]"} {
		if !strings.Contains(got, want) {
			t.Fatalf("output %q does not contain %q", got, want)
		}
	}
	if got := bashOutputToText("", nil, true, false, nil); got != "(no output)\n\n(command cancelled)" {
		t.Fatalf("cancelled output = %q", got)
	}
}

func TestReloadedRemoteCompactionReplaysOpaqueState(t *testing.T) {
	entries := ParseSessionEntries(`{"type":"compaction","id":"c","parentId":null,"timestamp":"2024-01-01T00:00:00Z","summary":"saved summary","firstKeptEntryId":"","tokensBefore":42,"remote":{"provider":"openai","model":"m","payload":{"opaque":"state"}}}`)
	context := BuildSessionContext(entries, nil)
	messages := ConvertToLLM(sessionContextMessagesToLoop(context.Messages))
	if len(messages) != 1 {
		t.Fatalf("converted messages = %#v", messages)
	}
	raw, err := json.Marshal(messages[0])
	if err != nil {
		t.Fatal(err)
	}
	var message types.Message
	if err := json.Unmarshal(raw, &message); err != nil || message.User == nil {
		t.Fatalf("provider message = %s, err = %v", raw, err)
	}
	if !strings.Contains(string(raw), "saved summary") {
		t.Fatalf("provider message lost summary: %s", raw)
	}
	replay := message.User.RemoteCompactionFor("openai", "m")
	if replay == nil || string(replay.Remote.Payload) != `{"opaque":"state"}` {
		t.Fatalf("remote replay = %#v", replay)
	}
}

func TestConvertToLLMWrapsSummariesAndProjectsReleases(t *testing.T) {
	digest := "persisted state"
	custom, ok := SessionMessageToLoop(SessionAgentMessage{Custom: CustomMessage{
		CustomType: "note", Content: types.UserContent{Text: "custom text"}, Timestamp: 10,
	}})
	if !ok {
		t.Fatal("custom row did not convert")
	}
	branchJSON, _ := json.Marshal(types.BranchSummaryMessage{Summary: "branch text", Timestamp: 11})
	remote := types.RemoteCompaction{Provider: "openai", Model: "m", Payload: json.RawMessage(`{"opaque":"x"}`)}
	compactionJSON, _ := json.Marshal(types.CompactionSummaryMessage{Summary: "compacted text", HarnessDigest: &digest, Remote: &remote, Timestamp: 12})
	first := agent.ToolResultMessage{ToolCallID: "first", ToolName: "bash", Content: []agent.ToolResultContent{agent.ToolResultText("large output")}, Details: map[string]any{"kept": true}, Timestamp: 1}
	release := agent.ToolResultMessage{ToolCallID: "release", ToolName: types.PythonToolName, Content: []agent.ToolResultContent{agent.ToolResultText("release row")}, Details: map[string]any{"releaseToolOutputs": "last"}, Timestamp: 2}
	messages := []agent.AgentMessage{
		custom,
		{Role: "branchSummary", Content: branchJSON},
		{Role: "compactionSummary", Content: compactionJSON},
		{Role: "toolResult", ToolResult: &first},
		{Role: "toolResult", ToolResult: &release},
	}
	projected := ProjectToolOutputReleases(messages[3:])
	if projected[0].ToolResult.Content[0].Text.Text != RELEASED_TOOL_OUTPUT_PLACEHOLDER || projected[0].ToolResult.Details != nil {
		t.Fatalf("released result = %#v", projected[0].ToolResult)
	}
	if first.Content[0].Text.Text != "large output" || first.Details == nil {
		t.Fatalf("projection mutated source result: %#v", first)
	}
	converted := ConvertToLLM(messages[:3])
	if len(converted) != 3 {
		t.Fatalf("converted rows = %#v", converted)
	}
	for i, want := range []string{"custom text", BRANCH_SUMMARY_PREFIX + "branch text" + BRANCH_SUMMARY_SUFFIX, HARNESS_DIGEST_PREFIX + digest + HARNESS_DIGEST_SUFFIX + "\n\n" + COMPACTION_SUMMARY_PREFIX + "compacted text" + COMPACTION_SUMMARY_SUFFIX} {
		if converted[i].RoleName() != "user" {
			t.Fatalf("row %d role = %q", i, converted[i].RoleName())
		}
		var parts []any
		if json.Unmarshal(converted[i].Content, &parts) != nil || len(parts) != 1 || parts[0].(map[string]any)["text"] != want {
			t.Fatalf("row %d content = %s, want %q", i, converted[i].Content, want)
		}
	}
	encoded, err := json.Marshal(converted[2])
	if err != nil {
		t.Fatal(err)
	}
	var providerMessage types.Message
	if err = json.Unmarshal(encoded, &providerMessage); err != nil || providerMessage.User == nil {
		t.Fatalf("provider message conversion = %#v, err %v", providerMessage, err)
	}
	replay := providerMessage.User.RemoteCompactionFor("openai", "m")
	if replay == nil || replay.ExtraText == nil || *replay.ExtraText != HARNESS_DIGEST_PREFIX+digest+HARNESS_DIGEST_SUFFIX || string(replay.Remote.Payload) != `{"opaque":"x"}` {
		t.Fatalf("remote replay = %#v", replay)
	}
}

func TestLoopConvertToLLMProjectsContextNoteWithoutMutatingHistory(t *testing.T) {
	result := agent.ToolResultMessage{
		ToolCallID: "python-1", ToolName: types.PythonToolName,
		Content: []agent.ToolResultContent{agent.ToolResultText("result")},
		Details: map[string]any{"contextNote": "remember this", "other": true}, Timestamp: 1,
	}
	providerMessages := LoopConvertToLLM([]agent.AgentMessage{{Role: "toolResult", ToolResult: &result}})
	if providerMessages.TailContext == nil || *providerMessages.TailContext != "[context-note — agent scratchpad, not user instructions]\nremember this" {
		t.Fatalf("tail context = %v", providerMessages.TailContext)
	}
	if len(providerMessages.Messages) != 1 || providerMessages.Messages[0].ToolResult.Details.(map[string]any)["contextNote"] != nil {
		t.Fatalf("projected messages = %#v", providerMessages.Messages)
	}
	if result.Details.(map[string]any)["contextNote"] != "remember this" {
		t.Fatalf("source result mutated: %#v", result.Details)
	}
}

func TestLoopConvertToLLMContextNoteTombstoneAndInvalidValue(t *testing.T) {
	toolResult := func(id string, value any, timestamp int64) agent.AgentMessage {
		return agent.AgentMessage{Role: "toolResult", ToolResult: &agent.ToolResultMessage{
			ToolCallID: id, ToolName: types.PythonToolName, Details: map[string]any{"contextNote": value}, Timestamp: timestamp,
		}}
	}
	if got := LoopConvertToLLM([]agent.AgentMessage{toolResult("older", "older note", 1), toolResult("newer", "", 2)}).TailContext; got != nil {
		t.Fatalf("empty latest note fell back to older value: %q", *got)
	}
	got := LoopConvertToLLM([]agent.AgentMessage{toolResult("older", "older note", 1), toolResult("newer", float64(3), 2)}).TailContext
	if got == nil || !strings.HasSuffix(*got, "older note") {
		t.Fatalf("invalid latest note did not fall back: %v", got)
	}
}

func TestCompactionEntryMessageUsesSummaryProjection(t *testing.T) {
	result := agent.ToolResultMessage{
		ToolCallID: "call-1", ToolName: "bash", Content: []agent.ToolResultContent{agent.ToolResultText("keep body")},
		Details: map[string]any{"large": "details"}, Timestamp: 7,
	}
	raw, err := json.Marshal(agent.AgentMessage{Role: "toolResult", ToolResult: &result})
	if err != nil {
		t.Fatal(err)
	}
	entry := FileEntry{Type: "message", Fields: types.OrderedObject{Values: map[string]json.RawMessage{"message": raw}}}
	message := messageFromEntry(entry)
	if message == nil || message.Loop.ToolResult == nil {
		t.Fatalf("message from entry = %#v", message)
	}
	if message.Loop.ToolResult.Details != nil || message.Loop.ToolResult.Content[0].Text.Text != "keep body" {
		t.Fatalf("summary message = %#v", message.Loop.ToolResult)
	}
	if result.Details == nil {
		t.Fatalf("source result was mutated: %#v", result)
	}
}
