package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
)

func sessionWireValue(message agent.AgentMessage) (map[string]any, error) {
	var encoded []byte
	var err error
	switch {
	case message.Assistant != nil:
		encoded, err = json.Marshal(message.Assistant)
	case message.User != nil:
		encoded, err = json.Marshal(message.User)
	case message.ToolResult != nil:
		encoded, err = json.Marshal(message.ToolResult)
	default:
		encoded, err = json.Marshal(message)
	}
	if err != nil {
		return nil, err
	}
	var value map[string]any
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	value["role"] = message.RoleName()
	return value, nil
}

// AgentEventValue converts one loop event to its daemon event envelope.
func agentEventValue(event agent.AgentEvent) (EngineEvent, bool, error) {
	payload := map[string]any{}
	var kind string
	switch event.Kind {
	case "agentStart":
		kind = "agent_start"
	case "agentEnd":
		kind = "agent_end"
		messages := make([]map[string]any, 0, len(event.Messages))
		for _, message := range event.Messages {
			value, err := sessionWireValue(message)
			if err != nil {
				return EngineEvent{}, false, err
			}
			messages = append(messages, value)
		}
		payload["messages"] = messages
		if event.Aborted {
			payload["aborted"] = true
		}
	case "turnStart":
		kind = "turn_start"
	case "turnEnd":
		if event.Message == nil {
			return EngineEvent{}, false, nil
		}
		kind = "turn_end"
		message, err := sessionWireValue(*event.Message)
		if err != nil {
			return EngineEvent{}, false, err
		}
		payload["message"] = message
		results := make([]map[string]any, 0, len(event.ToolResults))
		for _, result := range event.ToolResults {
			value, err := sessionWireValue(agent.AgentMessage{ToolResult: &result})
			if err != nil {
				return EngineEvent{}, false, err
			}
			results = append(results, value)
		}
		payload["toolResults"] = results
	case "messageUpdate":
		if event.Message == nil || event.Message.Assistant == nil || event.AssistantEvent == nil {
			return EngineEvent{}, false, nil
		}
		converted := core.AssistantMessageEventJSON(*event.AssistantEvent)
		if converted == nil {
			return EngineEvent{}, false, nil
		}
		stream := map[string]any{"type": converted["type"]}
		if delta, ok := converted["delta"]; ok {
			stream["delta"] = delta
		}
		message, err := sessionWireValue(*event.Message)
		if err != nil {
			return EngineEvent{}, false, err
		}
		kind = "assistant_update"
		payload["message"] = message
		payload["streamEvent"] = stream
	case "messageStart", "messageEnd":
		kind = "message_start"
		if event.Kind == "messageEnd" {
			kind = "message_end"
		}
		if event.Message != nil {
			value, err := sessionWireValue(*event.Message)
			if err != nil {
				return EngineEvent{}, false, err
			}
			payload["message"] = value
		}
	case "toolExecutionStart", "toolExecutionUpdate", "toolExecutionProgress", "toolExecutionEnd":
		switch event.Kind {
		case "toolExecutionStart":
			kind = "tool_execution_start"
		case "toolExecutionUpdate":
			kind = "tool_execution_update"
		case "toolExecutionProgress":
			kind = "tool_execution_progress"
		case "toolExecutionEnd":
			kind = "tool_execution_end"
		}
		payload["toolCallId"] = event.ToolCallID
		payload["toolName"] = event.ToolName
		if event.Args != nil {
			payload["args"] = event.Args
		}
		if event.Result != nil {
			payload["result"] = event.Result
		}
		if event.PartialResult != nil {
			payload["partialResult"] = event.PartialResult
		}
		if event.IsError {
			payload["isError"] = true
		}
		if event.ElapsedMS != 0 {
			payload["elapsedMs"] = event.ElapsedMS
		}
	default:
		return EngineEvent{}, false, nil
	}
	value, err := EngineEventValue(kind, payload)
	return value, true, err
}

func drainRunOnceQueuedDelivery(ctx context.Context, loop *agent.Agent, seats *runOnceSeatState, parked *atomic.Bool, ownsRun *atomic.Bool, aborted func() bool) (TurnOnceKind, error) {
	setParked := func(value bool) {
		if value {
			if parked.CompareAndSwap(false, true) {
				seats.setParked(true)
			}
		} else if parked.CompareAndSwap(true, false) {
			seats.setParked(false)
		}
	}
	setParked(true)
	defer setParked(false)
	for {
		if isRunOnceAborted(aborted) {
			return TurnOnceAborted, nil
		}
		if err := loop.WaitForIdle(ctx); err != nil {
			return TurnOnceAborted, nil
		}
		if isRunOnceAborted(aborted) {
			return TurnOnceAborted, nil
		}
		if !loop.HasQueuedMessages() {
			return TurnOnceQueued, nil
		}
		if err := seats.waitUntilOnlyParked(ctx); err != nil {
			return TurnOnceAborted, nil
		}
		if isRunOnceAborted(aborted) {
			return TurnOnceAborted, nil
		}
		if !loop.HasQueuedMessages() {
			return TurnOnceQueued, nil
		}
		setParked(false)
		ownsRun.Store(!loop.State().IsStreaming && !loop.HasActiveRun())
		err := loop.ContinueRun(ctx)
		if isRunOnceAborted(aborted) || ctx.Err() != nil {
			if ownsRun.Load() && !isBusyContinue(err) {
				loop.Abort()
				// Keep the listener attached until the canceled delivery settles.
				_ = loop.WaitForIdle(context.WithoutCancel(ctx))
			}
			ownsRun.Store(false)
			return TurnOnceAborted, nil
		}
		if err == nil {
			return TurnOnceMessage, nil
		}
		ownsRun.Store(false)
		if isNothingToContinue(err) {
			return TurnOnceQueued, nil
		}
		if isBusyContinue(err) {
			setParked(true)
			continue
		}
		return TurnOnceNone, err
	}
}

func isRunOnceAborted(aborted func() bool) bool {
	return aborted != nil && aborted()
}

func isNothingToContinue(err error) bool {
	var continuation *agent.AgentContinueError
	return errors.As(err, &continuation) && continuation.Code == agent.AgentContinueNothingToContinue
}

func isBusyContinue(err error) bool {
	var continuation *agent.AgentContinueError
	return errors.As(err, &continuation) && continuation.Code == agent.AgentContinueBusy
}
