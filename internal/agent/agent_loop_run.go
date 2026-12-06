package agent

import (
	"context"
	"errors"
)

func runAgentLoopOnce(ctx context.Context, current *AgentContext, config *AgentLoopConfig, emit AgentEventSink, signal *AbortSignal, streamFn StreamFn) ([]AgentMessage, error) {
	message, err := StreamAssistantResponse(ctx, current, config, signal, emit, streamFn)
	if err != nil {
		return nil, err
	}
	return []AgentMessage{{Role: "assistant", Assistant: &message}}, nil
}
func signalOrNever(s *AbortSignal) AbortSignal {
	if s != nil {
		return *s
	}
	return Never()
}

type assistantEventResult struct {
	event *AssistantMessageEvent
	err   error
}

func nextAssistantEvent(ctx context.Context, stream ModelStream, signal *AbortSignal) (*AssistantMessageEvent, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch := make(chan assistantEventResult, 1)
	go func() { e, err := stream.NextEvent(ctx); ch <- assistantEventResult{e, err} }()
	if signal == nil {
		select {
		case r := <-ch:
			return r.event, r.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	select {
	case r := <-ch:
		return r.event, r.err
	case <-signal.Aborted():
		cancel()
		return nil, AbortedError{}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func runAgentLoop(ctx context.Context, current *AgentContext, newMessages *[]AgentMessage, config *AgentLoopConfig, signal *AbortSignal, emit AgentEventSink, streamFn StreamFn) error {
	firstTurn := true
	var lastTurn *ShouldStopAfterTurnContext
	var pending []AgentMessage
	var err error
	if config.GetSteeringMessages != nil {
		pending, err = RaceWithOptionalAbort(ctx, config.GetSteeringMessages, signal)
		if err != nil {
			return err
		}
	}
	stopBefore := func() bool { return !firstTurn && config.ShouldStopBeforeTurn != nil && config.ShouldStopBeforeTurn() }
	for {
		hasMoreToolCalls := true
		for hasMoreToolCalls || len(pending) > 0 {
			if err := ThrowIfAbortedSignal(signal); err != nil {
				return emitAgentEnd(emit, *newMessages, true)
			}
			if firstTurn {
				firstTurn = false
			} else if emit != nil {
				if err := emit(AgentEvent{Kind: "turnStart"}); err != nil {
					return err
				}
			}
			if len(pending) > 0 {
				for _, message := range pending {
					m := message
					if emit != nil {
						if err := emit(AgentEvent{Kind: "messageStart", Message: &m}); err != nil {
							return err
						}
						if err := emit(AgentEvent{Kind: "messageEnd", Message: &m}); err != nil {
							return err
						}
					}
					current.Messages = append(current.Messages, m)
					*newMessages = append(*newMessages, m)
				}
				pending = nil
			}
			response, err := runAgentLoopOnce(ctx, current, config, emit, signal, streamFn)
			if err != nil {
				return err
			}
			if len(response) == 0 {
				return errors.New("agent response returned no message")
			}
			message := response[len(response)-1]
			assistant := message.Assistant
			if assistant == nil {
				return errors.New("agent response is not an assistant message")
			}
			*newMessages = append(*newMessages, message)
			if assistant.StopReason == StopReasonError || assistant.StopReason == StopReasonAborted {
				if emit != nil {
					if err := emit(AgentEvent{Kind: "turnEnd", Message: &message}); err != nil {
						return err
					}
				}
				return emitAgentEnd(emit, *newMessages, assistant.StopReason == StopReasonAborted)
			}
			calls := assistant.ToolCalls()
			var results []ToolResultMessage
			hasMoreToolCalls = false
			if len(calls) > 0 {
				batch, err := ExecuteToolCalls(ctx, *current, *assistant, config, calls, signalOrNever(signal), emit)
				if err != nil {
					return err
				}
				results = batch.Messages
				hasMoreToolCalls = !batch.Terminate
				for _, result := range results {
					current.Messages = append(current.Messages, AgentMessage{Role: "toolResult", ToolResult: &result, Timestamp: result.Timestamp})
					*newMessages = append(*newMessages, AgentMessage{Role: "toolResult", ToolResult: &result, Timestamp: result.Timestamp})
				}
			}
			if emit != nil {
				if err := emit(AgentEvent{Kind: "turnEnd", Message: &message, ToolResults: results}); err != nil {
					return err
				}
			}
			if signal != nil && signal.IsAborted() {
				return emitAgentEnd(emit, *newMessages, true)
			}
			lastTurn = &ShouldStopAfterTurnContext{Message: *assistant, ToolResults: results, Context: cloneAgentContext(*current), NewMessages: append([]AgentMessage(nil), (*newMessages)...)}
			if config.ShouldStopAfterTurn != nil {
				hook, turn := config.ShouldStopAfterTurn, *lastTurn
				stop, err := settlePostTurnCallback(ctx, signal, func(ctx context.Context) (bool, error) {
					return hook(ctx, turn)
				})
				if err != nil {
					return err
				}
				if stop.Aborted || stop.Value {
					return emitAgentEnd(emit, *newMessages, stop.Aborted)
				}
			}
			if stopBefore() {
				return emitAgentEnd(emit, *newMessages, false)
			}
			steering, err := settlePostTurnQueue(ctx, signal, config.GetSteeringMessages)
			if err != nil {
				return err
			}
			if steering.Aborted {
				return emitAgentEnd(emit, *newMessages, true)
			}
			pending = steering.Value
			if len(pending) == 0 && stopBefore() {
				return emitAgentEnd(emit, *newMessages, false)
			}
		}
		if stopBefore() {
			break
		}
		follow, err := settlePostTurnQueue(ctx, signal, config.GetFollowUpMessages)
		if err != nil {
			return err
		}
		if follow.Aborted {
			return emitAgentEnd(emit, *newMessages, true)
		}
		if len(follow.Value) > 0 {
			pending = follow.Value
			continue
		}
		if stopBefore() {
			break
		}
		if config.GetContinuationMessages != nil && lastTurn != nil {
			hook, turn := config.GetContinuationMessages, *lastTurn
			continuation, err := settlePostTurnCallback(ctx, signal, func(ctx context.Context) ([]AgentMessage, error) {
				return hook(ctx, turn, signalOrNever(signal))
			})
			if err != nil {
				return err
			}
			if continuation.Aborted {
				return emitAgentEnd(emit, *newMessages, true)
			}
			pending = continuation.Value
			if len(pending) > 0 {
				continue
			}
		}
		break
	}
	return emitAgentEnd(emit, *newMessages, false)
}
func cloneAgentContext(c AgentContext) AgentContext {
	c.Messages = append([]AgentMessage(nil), c.Messages...)
	c.Tools = append([]AgentTool(nil), c.Tools...)
	return c
}
func emitAgentEnd(emit AgentEventSink, messages []AgentMessage, aborted bool) error {
	if emit == nil {
		return nil
	}
	return emit(AgentEvent{Kind: "agentEnd", Messages: append([]AgentMessage(nil), messages...), Aborted: aborted})
}
