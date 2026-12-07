package agent

import (
	"context"
	"errors"
)

// StreamAssistantResponse transforms context, builds the provider request, and
// commits exactly one assistant message from the stream, including abort recovery.
func StreamAssistantResponse(ctx context.Context, current *AgentContext, config *AgentLoopConfig, signal *AbortSignal, emit AgentEventSink, streamFn StreamFn) (AssistantMessage, error) {
	var partial *AssistantMessage
	addedPartial := false
	message, err := streamAssistantResponse(ctx, current, config, signal, emit, streamFn, &partial, &addedPartial)
	if err != nil && ((signal != nil && signal.IsAborted() && IsAbortError(err)) || (ctx.Err() != nil && errors.Is(err, ctx.Err()))) {
		final := CreateAbortedAssistantMessage(*config, partial)
		row := AgentMessage{Role: "assistant", Assistant: &final}
		if addedPartial && len(current.Messages) > 0 {
			current.Messages[len(current.Messages)-1] = row
		} else {
			current.Messages = append(current.Messages, row)
			if emit != nil {
				if e := emit(AgentEvent{Kind: "messageStart", Message: &row}); e != nil {
					return AssistantMessage{}, e
				}
			}
		}
		if emit != nil {
			if e := emit(AgentEvent{Kind: "messageEnd", Message: &row}); e != nil {
				return AssistantMessage{}, e
			}
		}
		return final, nil
	}
	return message, err
}
func streamAssistantResponse(ctx context.Context, current *AgentContext, config *AgentLoopConfig, signal *AbortSignal, emit AgentEventSink, streamFn StreamFn, partial **AssistantMessage, addedPartial *bool) (AssistantMessage, error) {
	if signal != nil && signal.IsAborted() {
		return AssistantMessage{}, AbortedError{}
	}
	messages := append([]AgentMessage(nil), current.Messages...)
	var err error
	if config.TransformContext != nil {
		messages, err = RaceWithOptionalAbort(ctx, func(c context.Context) ([]AgentMessage, error) {
			return config.TransformContext(c, messages, signalOrNever(signal))
		}, signal)
		if err != nil {
			return AssistantMessage{}, err
		}
	}
	converted := ProviderMessages{Messages: messages}
	if config.ConvertToLlm != nil {
		converted, err = RaceWithOptionalAbort(ctx, func(c context.Context) (ProviderMessages, error) { return config.ConvertToLlm(c, messages) }, signal)
		if err != nil {
			return AssistantMessage{}, err
		}
	}
	if streamFn == nil {
		return AssistantMessage{}, errors.New("No stream function provided; the agent loop requires a model stream function")
	}
	apiKey := config.APIKey
	if config.GetApiKey != nil {
		apiKey, err = RaceWithOptionalAbort(ctx, func(c context.Context) (*string, error) { return config.GetApiKey(c, config.Model.Provider) }, signal)
		if err != nil {
			return AssistantMessage{}, err
		}
		if apiKey == nil {
			apiKey = config.APIKey
		}
	}
	system := current.SystemPrompt
	if config.GetSystemPrompt != nil {
		system = config.GetSystemPrompt()
	}
	llm := LlmContext{SystemPrompt: &system, Messages: converted.Messages, TailContext: converted.TailContext, Tools: make([]ToolDefinition, 0, len(current.Tools))}
	for _, tool := range current.Tools {
		llm.Tools = append(llm.Tools, ToolDefinition{Name: tool.Name(), Description: tool.Description(), Parameters: tool.Parameters()})
	}
	options := StreamRequestOptions{Temperature: config.Temperature, MaxTokens: config.MaxTokens, Reasoning: config.Reasoning, SessionID: config.SessionID, Transport: config.Transport, ServiceTier: config.ServiceTier, APIKey: apiKey, Signal: signalOrNever(signal)}
	streamCtx, cancelStream := context.WithCancel(ctx)
	stream, err := RaceWithOptionalAbort(ctx, func(context.Context) (ModelStream, error) {
		return streamFn(streamCtx, config.Model, llm, options)
	}, signal)
	if err != nil {
		cancelStream()
		return AssistantMessage{}, err
	}
	if stream == nil {
		cancelStream()
		return AssistantMessage{}, errors.New("stream function returned nil stream")
	}
	defer func() {
		stream.Close()
		cancelStream()
	}()
	for {
		event, e := nextAssistantEvent(ctx, stream, signal)
		if e != nil {
			stream.Close()
			return AssistantMessage{}, e
		}
		if event == nil {
			break
		}
		if event.Kind == "start" && event.Partial != nil {
			*partial = event.Partial
			*addedPartial = true
			row := AgentMessage{Role: "assistant", Assistant: event.Partial}
			current.Messages = append(current.Messages, row)
			if emit != nil {
				if e = emit(AgentEvent{Kind: "messageStart", Message: &row}); e != nil {
					return AssistantMessage{}, e
				}
			}
			continue
		}
		if event.IsDelta() && event.Partial != nil {
			*partial = event.Partial
			if !*addedPartial {
				*addedPartial = true
				row := AgentMessage{Role: "assistant", Assistant: event.Partial}
				current.Messages = append(current.Messages, row)
			} else {
				current.Messages[len(current.Messages)-1] = AgentMessage{Role: "assistant", Assistant: event.Partial}
			}
			if emit != nil {
				row := AgentMessage{Role: "assistant", Assistant: event.Partial}
				if e = emit(AgentEvent{Kind: "messageUpdate", Message: &row, AssistantEvent: event}); e != nil {
					return AssistantMessage{}, e
				}
			}
		}
		if terminal := event.TerminalMessage(); terminal != nil {
			final := *terminal
			result, resultErr := streamResult(ctx, stream, signal)
			if resultErr == nil {
				final = result
			} else if signal == nil || !signal.IsAborted() || !IsAbortError(resultErr) {
				return AssistantMessage{}, resultErr
			}
			return commitAssistant(current, final, *addedPartial, emit)
		}
	}
	final, err := streamResult(ctx, stream, signal)
	if err != nil {
		return AssistantMessage{}, err
	}
	return commitAssistant(current, final, *addedPartial, emit)
}
func commitAssistant(current *AgentContext, final AssistantMessage, added bool, emit AgentEventSink) (AssistantMessage, error) {
	row := AgentMessage{Role: "assistant", Assistant: &final}
	if added && len(current.Messages) > 0 {
		current.Messages[len(current.Messages)-1] = row
	} else {
		current.Messages = append(current.Messages, row)
		if emit != nil {
			if err := emit(AgentEvent{Kind: "messageStart", Message: &row}); err != nil {
				return AssistantMessage{}, err
			}
		}
	}
	if emit != nil {
		if err := emit(AgentEvent{Kind: "messageEnd", Message: &row}); err != nil {
			return AssistantMessage{}, err
		}
	}
	return final, nil
}
func streamResult(ctx context.Context, stream ModelStream, signal *AbortSignal) (AssistantMessage, error) {
	type response struct {
		message AssistantMessage
		err     error
	}
	ch := make(chan response, 1)
	go func() { m, e := stream.Result(); ch <- response{m, e} }()
	if signal == nil {
		select {
		case r := <-ch:
			return r.message, r.err
		case <-ctx.Done():
			return AssistantMessage{}, ctx.Err()
		}
	}
	select {
	case r := <-ch:
		return r.message, r.err
	case <-signal.Aborted():
		return AssistantMessage{}, AbortedError{}
	case <-ctx.Done():
		return AssistantMessage{}, ctx.Err()
	}
}
