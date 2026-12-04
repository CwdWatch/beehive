package agent

import (
	"context"
	"errors"
)

type PostTurnResult[T any] struct {
	Value   T
	Aborted bool
}

func RaceWithOptionalAbort[T any](ctx context.Context, operation func(context.Context) (T, error), signal *AbortSignal) (T, error) {
	if signal == nil {
		return operation(ctx)
	}
	return RaceWithAbort(ctx, operation, *signal)
}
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
func PollMessagesUnlessAborted[T any](signal *AbortSignal, poll func() ([]T, error)) ([]T, error) {
	if poll == nil || signal != nil && signal.IsAborted() {
		return []T{}, nil
	}
	v, e := poll()
	if errors.Is(e, context.Canceled) && signal != nil && signal.IsAborted() {
		return []T{}, nil
	}
	return v, e
}
