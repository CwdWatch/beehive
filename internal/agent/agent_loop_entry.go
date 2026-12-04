package agent

import (
	"context"
	"errors"
)

type StreamFn func(context.Context, Model, LlmContext, StreamRequestOptions) (ModelStream, error)

func RunAgentLoop(ctx context.Context, prompts []AgentMessage, agentContext AgentContext, config *AgentLoopConfig, emit AgentEventSink, signal *AbortSignal, streamFn StreamFn) ([]AgentMessage, error) {
	messages := append([]AgentMessage(nil), prompts...)
	current := agentContext
	current.Messages = append(append([]AgentMessage(nil), current.Messages...), prompts...)
	if emit != nil {
		if err := emit(AgentEvent{Kind: "agentStart"}); err != nil {
			return nil, err
		}
		if err := emit(AgentEvent{Kind: "turnStart"}); err != nil {
			return nil, err
		}
		for i := range prompts {
			m := prompts[i]
			if err := emit(AgentEvent{Kind: "messageStart", Message: &m}); err != nil {
				return nil, err
			}
			if err := emit(AgentEvent{Kind: "messageEnd", Message: &m}); err != nil {
				return nil, err
			}
		}
	}
	if config == nil {
		return messages, errors.New("agent loop configuration is nil")
	}
	if streamFn == nil {
		return messages, errors.New("agent loop stream function is nil")
	}
	if emit != nil {
		if err := emit(AgentEvent{Kind: "agentStart"}); err != nil {
			return nil, err
		}
		if err := emit(AgentEvent{Kind: "turnStart"}); err != nil {
			return nil, err
		}
	}
	if err := runAgentLoop(ctx, &current, &messages, config, signal, emit, streamFn); err != nil {
		return nil, err
	}
	return messages, nil
}
func RunAgentLoopContinue(ctx context.Context, current AgentContext, config *AgentLoopConfig, emit AgentEventSink, signal *AbortSignal, streamFn StreamFn) ([]AgentMessage, error) {
	if len(current.Messages) == 0 {
		return nil, errors.New("Cannot continue: no messages in context")
	}
	if current.Messages[len(current.Messages)-1].RoleName() == "assistant" {
		return nil, errors.New("Cannot continue from message role: assistant")
	}
	if config == nil || streamFn == nil {
		return nil, errors.New("agent loop requires config and stream function")
	}
	newMessages := []AgentMessage{}
	if emit != nil {
		if err := emit(AgentEvent{Kind: "agentStart"}); err != nil {
			return nil, err
		}
		if err := emit(AgentEvent{Kind: "turnStart"}); err != nil {
			return nil, err
		}
	}
	if err := runAgentLoop(ctx, &current, &newMessages, config, signal, emit, streamFn); err != nil {
		return nil, err
	}
	return newMessages, nil
}
