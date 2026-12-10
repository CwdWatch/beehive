package agent

import (
	"context"
	"encoding/json"
)

type PostTurnResult[T any] struct {
	Value   T
	Aborted bool
}

// RaceWithOptionalAbort keeps ordinary operation failures intact and uses the
// same typed cancellation marker as the provider loop when cancellation wins.
func RaceWithOptionalAbort[T any](ctx context.Context, operation func(context.Context) (T, error), signal *AbortSignal) (T, error) {
	if signal == nil {
		return operation(ctx)
	}
	return RaceWithAbort(ctx, operation, *signal)
}

// SettlePostTurn distinguishes an intentional abort from a post-turn failure.
func SettlePostTurn[T any](operation func() (T, error), signal *AbortSignal) (PostTurnResult[T], error) {
	value, err := operation()
	if err == nil {
		return PostTurnResult[T]{Value: value}, nil
	}
	if signal != nil && signal.IsAborted() && IsAbortError(err) {
		return PostTurnResult[T]{Aborted: true}, nil
	}
	return PostTurnResult[T]{}, err
}

func settlePostTurnCallback[T any](ctx context.Context, signal *AbortSignal, callback func(context.Context) (T, error)) (PostTurnResult[T], error) {
	return SettlePostTurn(func() (T, error) {
		return RaceWithOptionalAbort(ctx, callback, signal)
	}, signal)
}

func settlePostTurnQueue(ctx context.Context, signal *AbortSignal, poll func(context.Context) ([]AgentMessage, error)) (PostTurnResult[[]AgentMessage], error) {
	if poll == nil || signal != nil && signal.IsAborted() {
		return PostTurnResult[[]AgentMessage]{}, nil
	}
	return settlePostTurnCallback(ctx, signal, poll)
}

// CreateAbortedAssistantMessage keeps the useful partial response while
// replacing its terminal state with the canonical abort metadata.
func CreateAbortedAssistantMessage(config AgentLoopConfig, partial *AssistantMessage) AssistantMessage {
	message := AssistantMessage{Content: []AssistantContent{{Type: "text", Text: &TextContent{Text: ""}}}, API: config.Model.API, Provider: config.Model.Provider, Model: config.Model.ID, Usage: Usage{}, StopReason: StopReasonAborted, ErrorMessage: stringPointer(ABORT_ERROR_MESSAGE), Timestamp: NowMs()}
	if partial == nil {
		return message
	}
	message.Content = cloneAssistantContent(partial.Content)
	message.API = partial.API
	message.Provider = partial.Provider
	message.Model = partial.Model
	message.Usage = partial.Usage
	return message
}
func stringPointer(value string) *string { return &value }

func cloneAssistantContent(content []AssistantContent) []AssistantContent {
	out := make([]AssistantContent, len(content))
	for i, item := range content {
		out[i] = item
		if item.Text != nil {
			x := *item.Text
			if x.TextSignature != nil {
				sig := *x.TextSignature
				x.TextSignature = &sig
			}
			out[i].Text = &x
		}
		if item.Thinking != nil {
			x := *item.Thinking
			if x.ThinkingSignature != nil {
				sig := *x.ThinkingSignature
				x.ThinkingSignature = &sig
			}
			if x.Redacted != nil {
				b := *x.Redacted
				x.Redacted = &b
			}
			out[i].Thinking = &x
		}
		if item.ToolCall != nil {
			x := *item.ToolCall
			x.Arguments = append(json.RawMessage(nil), item.ToolCall.Arguments...)
			if item.ToolCall.ThoughtSignature != nil {
				sig := *item.ToolCall.ThoughtSignature
				x.ThoughtSignature = &sig
			}
			out[i].ToolCall = &x
		}
	}
	return out
}
