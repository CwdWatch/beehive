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
		handle := state.Session.Handle()
		if handle == nil || handle.Engine == nil || handle.Engine.Session == nil {
			return RPCError(command.ID, command.HasID, command.Command, "RPC session has no live engine"), true
		}
		_, err := handle.Engine.Session.PromptWithImages(message, RPCCommandImages(command.Payload), core.PromptOptions{StreamingBehavior: RPCCommandStreamingBehavior(command.Payload), ReturnAfterAccepted: true})
		if err != nil {
			return RPCError(command.ID, command.HasID, command.Command, fmt.Sprintf("%v", err)), true
		}
		return RPCSuccess(command.ID, command.HasID, command.Command, RPCResponseData{}), true
	case "steer", "follow_up":
		message, ok := command.Payload["message"].(string)
		if !ok {
			return RPCError(command.ID, command.HasID, command.Command, command.Command+" requires a message"), true
		}
		handle := state.Session.Handle()
		if handle == nil || handle.Engine == nil || handle.Engine.Session == nil {
			return RPCError(command.ID, command.HasID, command.Command, "RPC session has no live engine"), true
		}
		batch := []agent.AgentMessage{core.UserPromptMessage(message, RPCCommandImages(command.Payload))}
		if command.Command == "steer" {
			handle.Engine.Session.Agent.Steer(batch)
		} else {
			handle.Engine.Session.Agent.FollowUp(batch)
		}
		return RPCSuccess(command.ID, command.HasID, command.Command, RPCResponseData{}), true
	default:
		return nil, false
	}
}
