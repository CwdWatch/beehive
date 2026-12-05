package core

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestSessionCommandEchoAndFailureRowsCarryCommandDetails(t *testing.T) {
	command := SessionSlashCommand{Name: "compact", Args: "focus", Text: "/compact focus"}
	echo := sessionCommandEchoRow(command)
	if echo.CustomType != sessionSlashCommandCustomType || echo.Content.Text != command.Text || !echo.Display || echo.Timestamp == 0 {
		t.Fatalf("unexpected command echo: %+v", echo)
	}
	var details map[string]any
	if err := json.Unmarshal(echo.Details, &details); err != nil {
		t.Fatal(err)
	}
	commandDetails := details["command"].(map[string]any)
	if commandDetails["name"] != command.Name || commandDetails["args"] != command.Args || commandDetails["text"] != command.Text {
		t.Fatalf("echo command details = %#v", commandDetails)
	}
	failure := SessionCommandFailureRow(command, "bad command")
	var failureDetails map[string]any
	if err := json.Unmarshal(failure.Details, &failureDetails); err != nil {
		t.Fatal(err)
	}
	if failure.CustomType != sessionSlashCommandResultCustomType || failure.Content.Text != "Command failed: bad command" || failureDetails["success"] != false || failureDetails["severity"] != "error" || failureDetails["error"] != "bad command" {
		t.Fatalf("unexpected failure row: %+v, details %#v", failure, failureDetails)
	}
}

func TestExecuteAutonomousUpdatesRuntimeAndEmitsStatusRow(t *testing.T) {
	state := CreateAutonomousRuntimeState(nil, nil)
	execution := SessionCommandExecution{}
	if err := executeAutonomous(&SessionCommandParams{Autonomous: &state}, SessionSlashCommand{Name: "autonomous", Args: "on --max-turns 5"}, &execution); err != nil {
		t.Fatal(err)
	}
	if !state.Enabled || state.Limits.MaxTurns != 5 {
		t.Fatalf("autonomous state = %+v", state)
	}
	if len(execution.Messages) != 1 || execution.Messages[0].CustomType != AutonomousStatusCustomType || execution.Messages[0].Content.Text == "" {
		t.Fatalf("autonomous status rows = %+v", execution.Messages)
	}
	var details AgentAutonomousStatus
	if err := json.Unmarshal(execution.Messages[0].Details, &details); err != nil {
		t.Fatal(err)
	}
	if details.Enabled != state.Enabled || details.Limits.MaxTurns != state.Limits.MaxTurns {
		t.Fatalf("status details = %+v, state = %+v", details, state)
	}
}

func TestGoalStatusTextReflectsActiveGoal(t *testing.T) {
	state := types.EmptyGoalState()
	if got := goalStatusText(state); got != "No active goal." {
		t.Fatalf("idle status = %q", got)
	}
	objective := "ship it"
	state.Objective = &objective
	state.Status = types.GoalStatusActive
	if got := goalStatusText(state); got != "Goal active: ship it" {
		t.Fatalf("active status = %q", got)
	}
}
