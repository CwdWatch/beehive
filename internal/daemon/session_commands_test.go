package daemon

import (
	"context"
	"encoding/json"
	"testing"
)

func TestParsePromptSessionCommand(t *testing.T) {
	c := parsePromptSessionCommand("  /goal status")
	if c == nil || c.Name != "goal" || c.Args != "status" {
		t.Fatalf("command: %#v", c)
	}
	for _, text := range []string{"/model", "plain prompt", "goal status", "refine this", "compact context"} {
		if parsePromptSessionCommand(text) != nil {
			t.Fatalf("non-session command parsed: %q", text)
		}
	}
}
func TestCustomMessageValue(t *testing.T) {
	b := customMessageValue(map[string]any{"customType": "session_slash_command_result"})
	var row map[string]any
	if err := json.Unmarshal(b, &row); err != nil || row["role"] != "custom" {
		t.Fatalf("row=%s err=%v", b, err)
	}
}

type commandRunnerStub struct {
	execution sessionCommandExecution
	err       error
	events    []string
}

func (r *commandRunnerStub) ExecuteSessionCommand(_ context.Context, _ *SessionSlashCommand) (sessionCommandExecution, error) {
	r.events = append(r.events, "execute")
	return r.execution, r.err
}
func (r *commandRunnerStub) ReportBackgroundRefinement(any) {
	r.events = append(r.events, "refinement")
}
func (r *commandRunnerStub) ClearAutonomousContinuations() { r.events = append(r.events, "clear") }
func TestRunSessionCommandEmitsEchoBeforeExecutionAndHonorsAbort(t *testing.T) {
	runner := &commandRunnerStub{execution: sessionCommandExecution{Messages: []map[string]any{{"customType": "echo"}, {"customType": "result"}}}}
	var events []string
	exec, ok := runSessionCommand(context.Background(), runner, &SessionSlashCommand{Name: "goal", Text: "/goal"}, func(e sessionCommandEvent) bool { events = append(events, e["type"].(string)); return true })
	if !ok || exec == nil || len(events) != 2 || events[0] != "custom_message" || runner.events[0] != "execute" {
		t.Fatalf("events=%v runner=%v ok=%v", events, runner.events, ok)
	}
	runner = &commandRunnerStub{}
	_, ok = runSessionCommand(context.Background(), runner, &SessionSlashCommand{Name: "goal", Text: "/goal"}, func(sessionCommandEvent) bool { return false })
	if ok || len(runner.events) != 0 {
		t.Fatalf("abort ok=%v executed=%v", ok, runner.events)
	}
}
