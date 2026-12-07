package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// writeRPCCommandRow streams one persisted custom row using the normal message event pair.
func writeRPCCommandRow(state *RPCState, row types.CustomMessage) {
	encoded, err := json.Marshal(row)
	if err != nil {
		return
	}
	var wire map[string]any
	if err := json.Unmarshal(encoded, &wire); err != nil {
		return
	}
	writeRPCCommandWireRow(state, wire)
}

func writeRPCCommandWireRow(state *RPCState, wire map[string]any) {
	encoded, err := json.Marshal(wire)
	if err != nil {
		return
	}
	var rowValue map[string]any
	if err := json.Unmarshal(encoded, &rowValue); err != nil {
		return
	}
	rowValue["role"] = "custom"
	for _, kind := range []string{"message_start", "message_end"} {
		state.Session.WriteConnectionOutput(map[string]any{"type": kind, "message": rowValue})
	}
}

func drainRPCSessionContinuation(ctx context.Context, state *RPCState, engine *core.SessionEngine, continuation *types.CustomMessage) error {
	if continuation == nil {
		return nil
	}
	if _, err := engine.Session.PromptInjectedMessageWithBehavior(ctx, continuation, core.StreamingSteer); err != nil {
		return err
	}
	instance := engine.Session.Agent
	if err := instance.WaitForIdle(ctx); err != nil {
		return err
	}
	for instance.HasQueuedMessages() {
		if state.PumpSuspended.Load() {
			return nil
		}
		err := instance.ContinueRun(ctx)
		if err == nil {
			return nil
		}
		var continueErr *agent.AgentContinueError
		if errors.As(err, &continueErr) && continueErr.Code == agent.AgentContinueBusy {
			if err := instance.WaitForIdle(ctx); err != nil {
				return err
			}
			continue
		}
		return nil
	}
	return nil
}

func publishRPCGoalUpdate(state *RPCState, engine *core.SessionEngine) {
	goal := engine.GoalDriver.StateWithCreationElapsed()
	state.LastGoalMu.Lock()
	changed := !reflect.DeepEqual(core.GoalUpdateDedupeProjection(state.LastGoal), core.GoalUpdateDedupeProjection(goal))
	if changed {
		state.LastGoal = goal
	}
	state.LastGoalMu.Unlock()
	if changed {
		state.Session.WriteConnectionOutput(map[string]any{"type": "goal_update", "goal": goal})
	}
}

func runRPCSessionCommand(ctx context.Context, state *RPCState, handle *RPCEngineHandle, command core.SessionSlashCommand, images []agent.ImageContent) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	engine := handle.Engine
	isCompact := command.Name == "compact"
	var instructions *string
	if isCompact && command.Args != "" {
		instructions = &command.Args
	}
	writeRPCCommandWireRow(state, core.SessionCommandEcho(command))
	if isCompact {
		state.Compacting.Add(1)
		defer state.Compacting.Add(-1)
		engine.Session.Agent.Abort()
		if err := engine.Session.Agent.WaitForIdle(ctx); err != nil {
			state.Session.WriteConnectionOutput(RPCCompactionFrame("compaction_end", instructions, nil))
			return err
		}
		state.Session.WriteConnectionOutput(RPCCompactionFrame("compaction_start", instructions, nil))
	}
	state.SessionOps.Lock()
	state.AutonomousMu.Lock()
	params := core.SessionCommandParams{Model: handle.Model, APIKey: handle.APIKey, Autonomous: &state.Autonomous}
	execution, executeErr := engine.ExecuteSessionCommand(ctx, params, command, images)
	state.AutonomousMu.Unlock()
	state.SessionOps.Unlock()
	if execution.PendingRefinement != nil {
		startRPCRefinementResult(state, engine, execution.PendingRefinement)
	}
	if isCompact {
		if execution.Compaction != nil && execution.Compaction.IPythonState != nil {
			writeRPCCommandRow(state, *execution.Compaction.IPythonState)
		}
		var result any
		if execution.Compaction != nil {
			result = rpcCompactionExecutionResult(execution.Compaction)
		}
		state.Session.WriteConnectionOutput(RPCCompactionFrame("compaction_end", instructions, result))
	}
	for index, row := range execution.Messages {
		if index == 0 {
			continue
		}
		writeRPCCommandRow(state, row)
	}
	publishRPCGoalUpdate(state, engine)
	if executeErr != nil {
		return executeErr
	}
	if execution.Error != nil {
		return fmt.Errorf("%s", *execution.Error)
	}
	return drainRPCSessionContinuation(ctx, state, engine, execution.ContinuationMessage)
}

func reflectedJSONField(value any, names ...string) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(encoded, &fields) != nil {
		return nil
	}
	for _, name := range names {
		if field, ok := fields[name]; ok && string(field) != "null" {
			return field
		}
	}
	return nil
}

func rpcCompactionExecutionResult(compaction *core.CompactionExecution) any {
	result := reflectedJSONField(compaction, "result", "Result")
	entry := reflectedJSONField(compaction, "entry", "Entry")
	if len(result) == 0 {
		return nil
	}
	value, err := CompactionResultValue(result, entry)
	if err != nil {
		return nil
	}
	return value
}

func startRPCRefinementResult(state *RPCState, engine *core.SessionEngine, pending <-chan core.RPCRefinementResult) {
	go func() {
		result, ok := <-pending
		if !ok {
			result.Err = errors.New("refinement task ended without a result")
		}
		releaseAdmission := state.Session.AdmissionLease()
		defer releaseAdmission()
		current, releaseHandle := state.Session.HandleLease()
		defer releaseHandle()
		if current == nil || current.Engine != engine {
			return
		}
		if result.Err != nil {
			state.Session.WriteConnectionOutput(map[string]any{"type": "refine_failed", "error": result.Err.Error()})
			return
		}
		for _, row := range result.Value.Rows {
			writeRPCCommandRow(state, row)
		}
		state.Session.WriteConnectionOutput(map[string]any{"type": "refine_complete", "result": result.Value.Result})
	}()
}

// rpcPromptCommand handles prompt-family commands without changing their wire command names.
func rpcPromptCommand(ctx context.Context, state *RPCState, command RPCCommand) (map[string]any, bool) {
	switch command.Command {
	case "prompt":
		message, ok := command.Payload["message"].(string)
		if !ok {
			return RPCError(command.ID, command.HasID, command.Command, "prompt requires a message"), true
		}
		if state == nil || state.Session == nil {
			return RPCError(command.ID, command.HasID, command.Command, "RPC session has no live engine"), true
		}
		// The admission lease fences whole-session replacement through acceptance.
		releaseAdmission := state.Session.AdmissionLease()
		handle, releaseHandle := state.Session.HandleLease()
		if handle == nil || handle.Engine == nil || handle.Engine.Session == nil {
			releaseHandle()
			releaseAdmission()
			return RPCError(command.ID, command.HasID, command.Command, "RPC session has no live engine"), true
		}
		images := RPCCommandImages(command.Payload)
		outcome, err := handle.Engine.Session.PromptWithImagesContext(ctx, message, images, core.PromptOptions{StreamingBehavior: RPCCommandStreamingBehavior(command.Payload), ReturnAfterAccepted: true})
		if ctx.Err() != nil {
			state.PumpSuspended.Store(true)
		}
		if err != nil {
			releaseHandle()
			releaseAdmission()
			return RPCError(command.ID, command.HasID, command.Command, fmt.Sprintf("%v", err)), true
		}
		if ctx.Err() == nil {
			resumeRPCQueuePump(state)
		}
		if outcome.Kind == core.PromptOutcomeSessionCommand && outcome.SessionCommand != nil {
			commandErr := runRPCSessionCommand(ctx, state, handle, *outcome.SessionCommand, images)
			releaseHandle()
			releaseAdmission()
			kickRPCQueuePump(ctx, state, handle.Engine)
			if commandErr != nil {
				return RPCError(command.ID, command.HasID, command.Command, commandErr.Error()), true
			}
		} else {
			if err := ctx.Err(); err != nil {
				releaseHandle()
				releaseAdmission()
				return RPCError(command.ID, command.HasID, command.Command, err.Error()), true
			}
			kickRPCQueuePump(ctx, state, handle.Engine)
			releaseHandle()
			releaseAdmission()
		}
		return RPCSuccess(command.ID, command.HasID, command.Command, RPCResponseData{}), true
	case "steer", "follow_up":
		message, ok := command.Payload["message"].(string)
		if !ok {
			return RPCError(command.ID, command.HasID, command.Command, command.Command+" requires a message"), true
		}
		if state == nil || state.Session == nil {
			return RPCError(command.ID, command.HasID, command.Command, "RPC session has no live engine"), true
		}
		releaseAdmission := state.Session.AdmissionLease()
		handle, releaseHandle := state.Session.HandleLease()
		if handle == nil || handle.Engine == nil || handle.Engine.Session == nil {
			releaseHandle()
			releaseAdmission()
			return RPCError(command.ID, command.HasID, command.Command, "RPC session has no live engine"), true
		}
		batch := []agent.AgentMessage{core.UserPromptMessage(message, RPCCommandImages(command.Payload))}
		messageBatch := agent.AgentMessageBatch{Messages: batch}
		if command.Command == "steer" {
			handle.Engine.Session.Agent.Steer(messageBatch)
		} else {
			handle.Engine.Session.Agent.FollowUp(messageBatch)
		}
		resumeRPCQueuePump(state)
		kickRPCQueuePump(ctx, state, handle.Engine)
		releaseHandle()
		releaseAdmission()
		return RPCSuccess(command.ID, command.HasID, command.Command, RPCResponseData{}), true
	default:
		return nil, false
	}
}
