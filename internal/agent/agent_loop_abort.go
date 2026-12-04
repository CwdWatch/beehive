package agent

import (
	"context"
	"errors"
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

// PollMessagesUnlessAborted avoids calling the poller after cancellation and
// suppresses cancellation errors only when the signal actually fired.
func PollMessagesUnlessAborted[T any](signal *AbortSignal, poll func() ([]T, error)) ([]T, error) {
	if poll == nil || (signal != nil && signal.IsAborted()) {
		return []T{}, nil
	}
	values, err := poll()
	if err != nil && signal != nil && signal.IsAborted() && (IsAbortError(err) || errors.Is(err, context.Canceled)) {
		return []T{}, nil
	}
	return values, err
}

// CreateAbortedAssistantMessage keeps the useful partial response while
// replacing its terminal state with the canonical abort metadata.
func CreateAbortedAssistantMessage(config AgentLoopConfig, partial *AssistantMessage) AssistantMessage {
	message := AssistantMessage{Content: []AssistantContent{{Type: "text", Text: &TextContent{Text: ""}}}, API: config.Model.API, Provider: config.Model.Provider, Model: config.Model.ID, Usage: Usage{}, StopReason: StopReasonAborted, ErrorMessage: stringPointer(ABORT_ERROR_MESSAGE), Timestamp: NowMs()}
	if partial == nil {
		return message
	}
	message.Content = append([]AssistantContent(nil), partial.Content...)
	message.API = partial.API
	message.Provider = partial.Provider
	message.Model = partial.Model
	message.Usage = partial.Usage
	return message
}
func stringPointer(value string) *string { return &value }
