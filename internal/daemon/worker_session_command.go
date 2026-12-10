package daemon

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/csmoke66/beehive/internal/core"
)

// executeWorkerSessionCommand handles commands that do not admit a model turn.
func (w *Worker) executeWorkerSessionCommand(ctx context.Context, command *SessionSlashCommand, sink *WorkerTurnEventSink) error {
	emit := func(row any) error {
		event, err := EngineEventValue("custom_message", map[string]any{"message": row})
		if err != nil {
			return err
		}
		if !sink.Emit(event) {
			return context.Canceled
		}
		return nil
	}
	if err := emit(customMessageValue(sessionCommandRow(command, sessionSlashCommandType, command.Text, false, "", ""))); err != nil {
		return err
	}
	engine, ok := w.Engine.(*AgentSessionEngine)
	if !ok {
		return fmt.Errorf("session command execution is unavailable")
	}
	model, err := engine.SessionModel()
	if err == nil {
		err = engine.EnsureCoreSessionAsync(ctx, model)
	}
	if err != nil {
		_ = emit(customMessageValue(sessionCommandFailureRow(command, err)))
		return err
	}
	handles := engine.BuiltHandles()
	if handles == nil || handles.Session == nil {
		err = fmt.Errorf("session not built")
		_ = emit(customMessageValue(sessionCommandFailureRow(command, err)))
		return err
	}
	model, key := engine.ResolveRequestTarget(model)
	if command.Name == "autonomous" && engine.autonomousContinuation != nil {
		if _, parseErr := core.ParseAutonomousCommand(command.Args); parseErr == nil {
			if err := engine.autonomousContinuation.Clear(); err != nil {
				return err
			}
		}
	}
	engine.autonomousStateMu.Lock()
	result, err := handles.Session.ExecuteSessionCommand(ctx, core.SessionCommandParams{Model: model, APIKey: key, Autonomous: &engine.autonomousState}, core.SessionSlashCommand{Name: command.Name, Args: command.Args, Text: command.Text}, nil)
	engine.autonomousStateMu.Unlock()
	for index, row := range result.Messages {
		if index == 0 {
			continue
		}
		if emitErr := emit(row); emitErr != nil {
			return emitErr
		}
	}
	if result.PendingRefinement != nil {
		origin := w.refinementOrigin()
		go func() {
			completed, ok := <-result.PendingRefinement
			if !ok {
				w.emitRefinementEventForGeneration(origin, map[string]any{"type": "refine_failed", "error": "refinement task ended without a result"})
				return
			}
			if completed.Err != nil {
				w.emitRefinementEventForGeneration(origin, map[string]any{"type": "refine_failed", "error": completed.Err.Error()})
				return
			}
			for _, row := range completed.Value.Rows {
				encoded, marshalErr := json.Marshal(row)
				if marshalErr != nil {
					continue
				}
				var value map[string]any
				if json.Unmarshal(encoded, &value) != nil {
					continue
				}
				value["role"] = "custom"
				for _, kind := range []string{"message_start", "message_end"} {
					w.emitRefinementEventForGeneration(origin, map[string]any{"type": kind, "message": value})
				}
			}
			w.emitRefinementEventForGeneration(origin, map[string]any{"type": "refine_complete", "result": completed.Value.Result})
		}()
	}
	if err != nil {
		return err
	}
	if result.Error != nil {
		return fmt.Errorf("%s", *result.Error)
	}
	return nil
}
