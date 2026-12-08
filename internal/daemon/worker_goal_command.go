package daemon

import (
	"context"
	"fmt"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// executeWorkerGoalCommand persists a command and forwards its visible rows before its continuation.
func executeWorkerGoalCommand(ctx context.Context, engine *core.SessionEngine, command core.SessionSlashCommand, images []agent.ImageContent, emit func(EngineEvent) bool) (*types.CustomMessage, error) {
	send := func(row any) error {
		if emit == nil {
			return nil
		}
		event, err := EngineEventValue("custom_message", map[string]any{"message": row})
		if err != nil {
			return err
		}
		if !emit(event) {
			return context.Canceled
		}
		return nil
	}
	if err := send(core.SessionCommandEcho(command)); err != nil {
		return nil, err
	}
	execution, err := engine.ExecuteSessionCommand(ctx, core.SessionCommandParams{}, command, images)
	if err != nil {
		return nil, err
	}
	for _, row := range execution.Messages[1:] {
		if err := send(row); err != nil {
			return nil, err
		}
	}
	if execution.Error != nil {
		return nil, fmt.Errorf("%s", *execution.Error)
	}
	return execution.ContinuationMessage, nil
}
