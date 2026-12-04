package agent

import (
	"context"
	"errors"
)

func runAgentLoopOnce(ctx context.Context, current *AgentContext, config *AgentLoopConfig, emit AgentEventSink, signal *AbortSignal, streamFn StreamFn) ([]AgentMessage, error) {
	if signal != nil && signal.IsAborted() {
		return nil, AbortedError{}
	}
	var err error
	if config.TransformContext != nil {
		current.Messages, err = RaceWithOptionalAbort(ctx, func(opctx context.Context) ([]AgentMessage, error) {
			return config.TransformContext(opctx, current.Messages, signalOrNever(signal))
		}, signal)
		if err != nil {
			return nil, err
		}
	}
	converted := ProviderMessages{Messages: append([]AgentMessage(nil), current.Messages...)}
	if config.ConvertToLlm != nil {
		converted, err = RaceWithOptionalAbort(ctx, func(opctx context.Context) (ProviderMessages, error) {
			return config.ConvertToLlm(opctx, current.Messages)
		}, signal)
		if err != nil {
			return nil, err
		}
	}
	system := current.SystemPrompt
	if config.GetSystemPrompt != nil {
		system = config.GetSystemPrompt()
	}
	llm := LlmContext{Messages: converted.Messages, TailContext: converted.TailContext, Tools: make([]ToolDefinition, 0, len(current.Tools))}
	llm.SystemPrompt = &system
	for _, tool := range current.Tools {
		llm.Tools = append(llm.Tools, ToolDefinition{Name: tool.Name(), Description: tool.Description(), Parameters: tool.Parameters()})
	}
	apiKey := config.APIKey
	if config.GetApiKey != nil {
		apiKey, err = RaceWithOptionalAbort(ctx, func(opctx context.Context) (*string, error) { return config.GetApiKey(opctx, config.Model.Provider) }, signal)
		if err != nil {
			return nil, err
		}
		if apiKey == nil {
			apiKey = config.APIKey
		}
	}
	opts := StreamRequestOptions{Reasoning: config.Reasoning, Signal: signalOrNever(signal), APIKey: apiKey, SessionID: config.SessionID, Transport: config.Transport, ServiceTier: config.ServiceTier, Temperature: config.Temperature, MaxTokens: config.MaxTokens}
	stream, err := RaceWithOptionalAbort(ctx, func(opctx context.Context) (ModelStream, error) { return streamFn(opctx, config.Model, llm, opts) }, signal)
	if err != nil {
		return nil, err
	}
	if stream == nil {
		return nil, errors.New("stream function returned nil stream")
	}
	defer stream.Close()
	started := false
	for {
		if signal != nil && signal.IsAborted() {
			stream.Close()
			return nil, AbortedError{}
		}
		event, e := nextAssistantEvent(ctx, stream, signal)
		if e != nil {
			if signal != nil && signal.IsAborted() && IsAbortError(e) {
				stream.Close()
				var partial *AssistantMessage
				if len(current.Messages) > 0 {
					last := current.Messages[len(current.Messages)-1]
					partial = last.Assistant
				}
				aborted := CreateAbortedAssistantMessage(*config, partial)
				msg := AgentMessage{Role: "assistant", Assistant: &aborted}
				if partial == nil && emit != nil {
					if emitErr := emit(AgentEvent{Kind: "messageStart", Message: &msg}); emitErr != nil {
						return nil, emitErr
					}
				}
				if len(current.Messages) > 0 && current.Messages[len(current.Messages)-1].RoleName() == "assistant" {
					current.Messages[len(current.Messages)-1] = msg
				} else {
					current.Messages = append(current.Messages, msg)
				}
				if emit != nil {
					if emitErr := emit(AgentEvent{Kind: "messageEnd", Message: &msg}); emitErr != nil {
						return nil, emitErr
					}
				}
				return []AgentMessage{msg}, nil
			}
			return nil, e
		}
		if event == nil {
			break
		}
		if event.Partial != nil {
			partial := AgentMessage{Role: "assistant", Assistant: event.Partial}
			if !started {
				started = true
				if emit != nil {
					if e = emit(AgentEvent{Kind: "messageStart", Message: &partial}); e != nil {
						return nil, e
					}
				}
			}
			if len(current.Messages) > 0 && current.Messages[len(current.Messages)-1].RoleName() == "assistant" {
				current.Messages[len(current.Messages)-1] = partial
			} else {
				current.Messages = append(current.Messages, partial)
			}
			if emit != nil {
				if e = emit(AgentEvent{Kind: "messageUpdate", Message: &partial}); e != nil {
					return nil, e
				}
			}
		}
		if event.TerminalMessage() != nil {
			msg := AgentMessage{Role: "assistant", Assistant: event.TerminalMessage()}
			if !started && emit != nil {
				if e = emit(AgentEvent{Kind: "messageStart", Message: &msg}); e != nil {
					return nil, e
				}
			}
			if len(current.Messages) > 0 && current.Messages[len(current.Messages)-1].RoleName() == "assistant" {
				current.Messages[len(current.Messages)-1] = msg
			} else {
				current.Messages = append(current.Messages, msg)
			}
			if emit != nil {
				if e = emit(AgentEvent{Kind: "messageEnd", Message: &msg}); e != nil {
					return nil, e
				}
			}
			return []AgentMessage{msg}, nil
		}
	}
	result, err := stream.Result()
	if err != nil {
		return nil, err
	}
	msg := AgentMessage{Role: "assistant", Assistant: &result}
	if !started && emit != nil {
		if err := emit(AgentEvent{Kind: "messageStart", Message: &msg}); err != nil {
			return nil, err
		}
	}
	if len(current.Messages) > 0 && current.Messages[len(current.Messages)-1].RoleName() == "assistant" {
		current.Messages[len(current.Messages)-1] = msg
	} else {
		current.Messages = append(current.Messages, msg)
	}
	if emit != nil {
		if err := emit(AgentEvent{Kind: "messageEnd", Message: &msg}); err != nil {
			return nil, err
		}
	}
	return []AgentMessage{msg}, nil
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
					if emit != nil {
						m := AgentMessage{Role: "toolResult", ToolResult: &result, Timestamp: result.Timestamp}
						if err := emit(AgentEvent{Kind: "messageStart", Message: &m}); err != nil {
							return err
						}
						if err := emit(AgentEvent{Kind: "messageEnd", Message: &m}); err != nil {
							return err
						}
					}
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
				stop, err := config.ShouldStopAfterTurn(ctx, *lastTurn)
				if err != nil {
					if signal != nil && signal.IsAborted() {
						return emitAgentEnd(emit, *newMessages, true)
					}
					return err
				}
				if stop {
					return emitAgentEnd(emit, *newMessages, false)
				}
			}
			if stopBefore() {
				return emitAgentEnd(emit, *newMessages, false)
			}
			if config.GetSteeringMessages != nil {
				pending, err = config.GetSteeringMessages(ctx)
				if err != nil {
					if signal != nil && signal.IsAborted() {
						return emitAgentEnd(emit, *newMessages, true)
					}
					return err
				}
			}
			if len(pending) == 0 && stopBefore() {
				return emitAgentEnd(emit, *newMessages, false)
			}
		}
		if stopBefore() {
			break
		}
		var follow []AgentMessage
		if config.GetFollowUpMessages != nil {
			follow, err = config.GetFollowUpMessages(ctx)
			if err != nil {
				if signal != nil && signal.IsAborted() {
					return emitAgentEnd(emit, *newMessages, true)
				}
				return err
			}
		}
		if len(follow) > 0 {
			pending = follow
			continue
		}
		if config.GetContinuationMessages != nil && lastTurn != nil {
			pending, err = config.GetContinuationMessages(ctx, *lastTurn, signalOrNever(signal))
			if err != nil {
				if signal != nil && signal.IsAborted() {
					return emitAgentEnd(emit, *newMessages, true)
				}
				return err
			}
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
