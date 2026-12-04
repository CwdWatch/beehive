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
		current.Messages, err = config.TransformContext(ctx, current.Messages, signalOrNever(signal))
		if err != nil {
			return nil, err
		}
	}
	converted := ProviderMessages{Messages: append([]AgentMessage(nil), current.Messages...)}
	if config.ConvertToLlm != nil {
		converted, err = config.ConvertToLlm(ctx, current.Messages)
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
		apiKey, err = config.GetApiKey(ctx, config.Model.Provider)
		if err != nil {
			return nil, err
		}
		if apiKey == nil {
			apiKey = config.APIKey
		}
	}
	opts := StreamRequestOptions{Reasoning: config.Reasoning, Signal: signalOrNever(signal), APIKey: apiKey, SessionID: config.SessionID, Transport: config.Transport, ServiceTier: config.ServiceTier, Temperature: config.Temperature, MaxTokens: config.MaxTokens}
	stream, err := streamFn(ctx, config.Model, llm, opts)
	if err != nil {
		return nil, err
	}
	if stream == nil {
		return nil, errors.New("stream function returned nil stream")
	}
	defer stream.Close()
	for {
		if signal != nil && signal.IsAborted() {
			return nil, AbortedError{}
		}
		event, e := stream.NextEvent()
		if e != nil {
			return nil, e
		}
		if event == nil {
			break
		}
		if event.Partial != nil {
			partial := AgentMessage{Role: "assistant", Assistant: event.Partial}
			if emit != nil {
				if e = emit(AgentEvent{Kind: "messageUpdate", Message: &partial}); e != nil {
					return nil, e
				}
			}
		}
		if event.TerminalMessage() != nil {
			msg := AgentMessage{Role: "assistant", Assistant: event.TerminalMessage()}
			current.Messages = append(current.Messages, msg)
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
	current.Messages = append(current.Messages, msg)
	return []AgentMessage{msg}, nil
}
func signalOrNever(s *AbortSignal) AbortSignal {
	if s != nil {
		return *s
	}
	return Never()
}
