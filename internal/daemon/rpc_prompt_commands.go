package daemon

import (
	"context"
	"fmt"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
)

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
		handle := state.Session.Handle()
		if handle == nil || handle.Engine == nil || handle.Engine.Session == nil {
			releaseAdmission()
			return RPCError(command.ID, command.HasID, command.Command, "RPC session has no live engine"), true
		}
		stopAbort := context.AfterFunc(ctx, handle.Engine.Session.Agent.Abort)
		_, err := handle.Engine.Session.PromptWithImages(message, RPCCommandImages(command.Payload), core.PromptOptions{StreamingBehavior: RPCCommandStreamingBehavior(command.Payload), ReturnAfterAccepted: true})
		stopAbort()
		releaseAdmission()
		if ctx.Err() != nil {
			state.PumpSuspended.Store(true)
		}
		if err != nil {
			return RPCError(command.ID, command.HasID, command.Command, fmt.Sprintf("%v", err)), true
		}
		if err := ctx.Err(); err != nil {
			return RPCError(command.ID, command.HasID, command.Command, err.Error()), true
		}
		resumeRPCQueuePump(state)
		kickRPCQueuePump(ctx, state, handle.Engine)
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
		handle := state.Session.Handle()
		if handle == nil || handle.Engine == nil || handle.Engine.Session == nil {
			releaseAdmission()
			return RPCError(command.ID, command.HasID, command.Command, "RPC session has no live engine"), true
		}
		batch := []agent.AgentMessage{core.UserPromptMessage(message, RPCCommandImages(command.Payload))}
		if command.Command == "steer" {
			handle.Engine.Session.Agent.Steer(batch)
		} else {
			handle.Engine.Session.Agent.FollowUp(batch)
		}
		resumeRPCQueuePump(state)
		kickRPCQueuePump(ctx, state, handle.Engine)
		releaseAdmission()
		return RPCSuccess(command.ID, command.HasID, command.Command, RPCResponseData{}), true
	default:
		return nil, false
	}
}
