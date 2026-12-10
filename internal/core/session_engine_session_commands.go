package core

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

const (
	sessionSlashCommandCustomType       = "session_slash_command"
	sessionSlashCommandResultCustomType = "session_slash_command_result"
)

// SessionCommandParams contains the model and runtime state supplied by the host.
type SessionCommandParams struct {
	Model      types.Model
	APIKey     *string
	Autonomous *AutonomousRuntimeState
}

// RPCRefinementResult is the completed result of a background refinement.
type RPCRefinementResult = refinementTaskResult

// StartRPCRefinement schedules a user-requested refinement and exposes completion to the RPC host.
func (s *AgentSession) StartRPCRefinement(options RefineOptions, model types.Model, apiKey *string) <-chan RPCRefinementResult {
	return s.startRefinement(options, RefinementUser, model, apiKey)
}

// CompactionExecution is the durable compaction entry and its client-facing outcome.
type CompactionExecution struct {
	Entry        types.CompactionEntry
	Result       CompactionResult
	IPythonState *types.CustomMessage
}

// SessionCommandExecution contains the rows and follow-up work produced by one command.
type SessionCommandExecution struct {
	Command             SessionSlashCommand
	Result              string
	Success             bool
	Severity            string
	Error               *string
	Messages            []types.CustomMessage
	Compaction          *CompactionExecution
	CompactionSkipped   *string
	ContinuationMessage *types.CustomMessage
	PendingRefinement   <-chan RPCRefinementResult
}

func (execution *SessionCommandExecution) pushMessage(message types.CustomMessage) {
	execution.Messages = append(execution.Messages, message)
}

func commandDetails(command SessionSlashCommand) map[string]any {
	return map[string]any{"command": map[string]any{"name": command.Name, "args": command.Args, "text": command.Text}}
}

func sessionCommandEchoRow(command SessionSlashCommand) types.CustomMessage {
	details, _ := json.Marshal(commandDetails(command))
	return types.CustomMessage{
		CustomType: "session_slash_command",
		Content:    types.UserContent{Text: command.Text},
		Display:    true,
		Details:    details,
		Timestamp:  NowMillis(),
		Rest:       types.NewOrderedObject(),
	}
}

// SessionCommandEcho returns the wire-shaped durable echo row.
func SessionCommandEcho(command SessionSlashCommand) map[string]any {
	encoded, err := json.Marshal(sessionCommandEchoRow(command))
	if err != nil {
		return nil
	}
	var row map[string]any
	if json.Unmarshal(encoded, &row) != nil {
		return nil
	}
	return row
}

func slashCommandResult(command SessionSlashCommand, content string, success bool, severity string, errorText *string, display bool) types.CustomMessage {
	details := commandDetails(command)
	details["success"] = success
	details["severity"] = severity
	if errorText != nil {
		details["error"] = *errorText
	}
	encoded, _ := json.Marshal(details)
	return types.CustomMessage{
		CustomType: sessionSlashCommandResultCustomType,
		Content:    types.UserContent{Text: content},
		Display:    display,
		Details:    encoded,
		Timestamp:  NowMillis(),
		Rest:       types.NewOrderedObject(),
	}
}

// SessionCommandFailureRow is the durable failure result row for a command.
func SessionCommandFailureRow(command SessionSlashCommand, err string) types.CustomMessage {
	return slashCommandResult(command, "Command failed: "+err, false, "error", &err, true)
}

// SessionCommandFailure preserves the execution summary helper used by callers.
func SessionCommandFailure(command SessionSlashCommand, err string) SessionCommandExecution {
	return SessionCommandExecution{Command: command, Result: "Command failed: " + err, Success: false, Severity: "error", Error: &err,
		Messages: []types.CustomMessage{SessionCommandFailureRow(command, err)}}
}

func goalStatusText(state types.GoalState) string {
	if state.Objective != nil && state.Status != types.GoalStatusIdle {
		return fmt.Sprintf("Goal %s: %s", state.Status.Slug(), *state.Objective)
	}
	return "No active goal."
}

// ExecuteSessionCommand executes a slash command and returns its durable rows and follow-up work.
func (engine *SessionEngine) ExecuteSessionCommand(ctx context.Context, params SessionCommandParams, command SessionSlashCommand, images []agent.ImageContent) (SessionCommandExecution, error) {
	if err := ctx.Err(); err != nil {
		return SessionCommandExecution{}, err
	}
	execution := executeSessionCommand(ctx, engine, &params, command, images)
	if err := ctx.Err(); err != nil {
		return execution, err
	}
	return execution, nil
}

func executeSessionCommand(ctx context.Context, engine *SessionEngine, params *SessionCommandParams, command SessionSlashCommand, images []agent.ImageContent) SessionCommandExecution {
	execution := SessionCommandExecution{Command: command}
	echo := sessionCommandEchoRow(command)
	execution.pushMessage(echo)
	if err := persistRows(engine, []types.CustomMessage{echo}); err != nil {
		errorText := err.Error()
		execution.Error = &errorText
		return execution
	}
	if command.Name == "refine" {
		if loopMessage, ok := SessionMessageToLoop(SessionAgentMessage{Custom: echo}); ok && engine.Session != nil && engine.Session.Agent != nil {
			engine.Session.Agent.AppendMessages([]agent.AgentMessage{loopMessage})
		}
	}
	var commandErr error
	switch command.Name {
	case "compact":
		commandErr = executeCompact(ctx, engine, params, command, &execution)
	case "refine":
		commandErr = executeRefine(engine, params, command, &execution)
	case "goal":
		commandErr = executeGoal(engine, command, images, &execution)
	case "autonomous":
		commandErr = executeAutonomous(params, command, &execution)
	default:
		commandErr = fmt.Errorf("Unknown session command: %s", command.Name)
	}
	if commandErr != nil {
		message := commandErr.Error()
		execution.pushMessage(slashCommandResult(command, "Command failed: "+message, false, "error", &message, true))
		execution.Error = &message
	}
	if err := persistRows(engine, execution.Messages[1:]); err != nil {
		errorText := err.Error()
		execution.Error = &errorText
	}
	if command.Name == "refine" {
		loopMessages := make([]agent.AgentMessage, 0, len(execution.Messages)-1)
		for _, row := range execution.Messages[1:] {
			if converted, ok := SessionMessageToLoop(SessionAgentMessage{Custom: row}); ok {
				loopMessages = append(loopMessages, converted)
			}
		}
		if engine.Session != nil && engine.Session.Agent != nil {
			engine.Session.Agent.AppendMessages(loopMessages)
		}
	} else {
		syncLiveContext(engine)
	}
	return execution
}

func syncLiveContext(engine *SessionEngine) {
	if engine == nil || engine.Session == nil || engine.Session.Session == nil || engine.Session.Agent == nil {
		return
	}
	loopMessages := sessionContextMessagesToLoop(engine.Session.Session.ActiveContext().Messages)
	engine.Session.Agent.SetMessages(loopMessages)
}

func executeCompact(ctx context.Context, engine *SessionEngine, params *SessionCommandParams, command SessionSlashCommand, execution *SessionCommandExecution) error {
	if engine == nil || engine.Session == nil {
		return fmt.Errorf("session is unavailable")
	}
	var instructions *string
	if command.Args != "" {
		instructions = &command.Args
	}
	controller := agent.NewAbortController()
	stopAbort := context.AfterFunc(ctx, controller.Abort)
	defer stopAbort()
	abort := controller.Signal()
	outcome, err := engine.Session.Compact(instructions, params.Model, params.APIKey, &abort)
	if err != nil {
		return err
	}
	if outcome.Run == nil {
		skipped := outcome.Skipped
		execution.CompactionSkipped = &skipped
		return nil
	}
	execution.Compaction = &CompactionExecution{Entry: outcome.Run.Entry, Result: outcome.Run.Result, IPythonState: outcome.Run.IPythonState}
	return nil
}

func executeRefine(engine *SessionEngine, params *SessionCommandParams, command SessionSlashCommand, execution *SessionCommandExecution) error {
	if engine == nil || engine.Session == nil {
		return fmt.Errorf("session is unavailable")
	}
	options, parseErr := ParseRefineCommandOptions(command.Args)
	if parseErr != "" {
		return fmt.Errorf("%s", parseErr)
	}
	apiKey := params.APIKey
	params.APIKey = nil
	execution.PendingRefinement = engine.Session.StartRPCRefinement(RefineOptions{Global: options.Global, Instructions: options.Instructions, RollbackID: options.RollbackID}, params.Model, apiKey)
	return nil
}

func executeGoal(engine *SessionEngine, command SessionSlashCommand, images []agent.ImageContent, execution *SessionCommandExecution) error {
	if engine == nil || engine.Session == nil || engine.GoalDriver == nil {
		return fmt.Errorf("goal runtime is unavailable")
	}
	goal, err := ParseGoalCommand(command.Args)
	if err != nil {
		return err
	}
	engine.goalMu.Lock()
	cleared := false
	var continuation *types.CustomMessage
	switch goal.Kind {
	case GoalStatusCommand:
	case GoalClearCommand:
		if err := engine.PurgeQueuedGoalContexts(); err != nil {
			engine.goalMu.Unlock()
			return err
		}
		state := engine.GoalDriver.State()
		cleared = state.Objective != nil && state.Status != types.GoalStatusIdle
		if err := engine.GoalDriver.Clear(engine.Session.Session); err != nil {
			engine.goalMu.Unlock()
			return err
		}
	case GoalPauseCommand:
		if err := engine.PurgeQueuedGoalContexts(); err != nil {
			engine.goalMu.Unlock()
			return err
		}
		if err := engine.GoalDriver.Pause(engine.Session.Session, "Paused by user"); err != nil {
			engine.goalMu.Unlock()
			return err
		}
	case GoalResumeCommand:
		message, err := engine.GoalDriver.Resume(engine.Session.Session)
		if err != nil {
			engine.goalMu.Unlock()
			return err
		}
		continuation = message
	case GoalStartCommand:
		if err := engine.PurgeQueuedGoalContexts(); err != nil {
			engine.goalMu.Unlock()
			return err
		}
		state, err := engine.GoalDriver.Start(engine.Session.Session, goal.Objective, goal.TokenBudget)
		if err != nil {
			engine.goalMu.Unlock()
			return err
		}
		message := GoalContextMessage(state, GoalContextContinuation)
		if len(images) > 0 {
			blocks := make([]types.UserContentBlock, 0, len(images)+1)
			blocks = append(blocks, types.UserContentBlock{Type: "text", Text: message.Content.Text})
			for _, image := range images {
				blocks = append(blocks, types.UserContentBlock{Type: "image", Data: image.Data, MimeType: image.MimeType})
			}
			message.Content = types.UserContent{Blocks: blocks}
		}
		continuation = &message
	default:
		engine.goalMu.Unlock()
		return fmt.Errorf("unsupported goal command")
	}
	statusText := "Goal cleared."
	if !cleared {
		statusText = goalStatusText(*engine.GoalDriver.State())
	}
	engine.goalMu.Unlock()
	execution.pushMessage(slashCommandResult(command, statusText, true, "info", nil, true))
	execution.ContinuationMessage = continuation
	return nil
}

func executeAutonomous(params *SessionCommandParams, command SessionSlashCommand, execution *SessionCommandExecution) error {
	if params.Autonomous == nil {
		return fmt.Errorf("autonomous runtime is unavailable")
	}
	parsed, err := ParseAutonomousCommand(command.Args)
	if err != nil {
		return err
	}
	switch parsed.Kind {
	case AutonomousStatusCommand:
	case AutonomousOnCommand:
		SetAutonomousEnabled(params.Autonomous, true)
		SetAutonomousLimits(params.Autonomous, parsed.Config)
	case AutonomousOffCommand:
		SetAutonomousEnabled(params.Autonomous, false)
	default:
		return fmt.Errorf("unsupported autonomous command")
	}
	status := AutonomousStatus(params.Autonomous)
	details, _ := json.Marshal(status)
	execution.pushMessage(types.CustomMessage{CustomType: AutonomousStatusCustomType, Content: types.UserContent{Text: FormatAutonomousStatus(status)}, Display: true, Details: details, Timestamp: NowMillis(), Rest: types.NewOrderedObject()})
	return nil
}

func persistRows(engine *SessionEngine, rows []types.CustomMessage) error {
	if engine == nil || engine.Session == nil || engine.Session.Session == nil {
		return fmt.Errorf("session is unavailable")
	}
	for _, message := range rows {
		if _, err := engine.Session.Session.AppendCustomMessage(message.CustomType, message.Content, message.Display, message.Details); err != nil {
			return err
		}
	}
	return engine.Session.Session.FlushNow()
}
