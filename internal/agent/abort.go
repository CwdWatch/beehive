package agent

import (
	"context"
	"errors"
)

type AbortedError struct{}

func (AbortedError) Error() string { return ABORT_ERROR_MESSAGE }

const ABORT_ERROR_MESSAGE = "Request was aborted"

func AbortedErrorValue() error    { return AbortedError{} }
func IsAbortError(err error) bool { var target AbortedError; return errors.As(err, &target) }

type AbortSignal struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func NewAbortSignal() AbortSignal {
	c, x := context.WithCancel(context.Background())
	return AbortSignal{c, x}
}
func Never() AbortSignal                       { return NewAbortSignal() }
func (s AbortSignal) IsAborted() bool          { return s.ctx.Err() != nil }
func (s AbortSignal) Aborted() <-chan struct{} { return s.ctx.Done() }

type AbortController struct{ signal AbortSignal }

func NewAbortController() *AbortController     { return &AbortController{NewAbortSignal()} }
func (c *AbortController) Signal() AbortSignal { return c.signal }
func (c *AbortController) Abort()              { c.signal.cancel() }
func (c *AbortController) IsAborted() bool     { return c.signal.IsAborted() }
func RaceWithAbort[T any](ctx context.Context, operation func(context.Context) (T, error), signal AbortSignal) (T, error) {
	var zero T
	if signal.IsAborted() {
		return zero, AbortedError{}
	}
	opctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	var value T
	var err error
	go func() { value, err = operation(opctx); close(done) }()
	select {
	case <-signal.Aborted():
		cancel()
		return zero, AbortedError{}
	case <-ctx.Done():
		cancel()
		return zero, ctx.Err()
	case <-done:
		return value, err
	}
}
func ThrowIfAborted(s AbortSignal) error {
	if s.IsAborted() {
		return AbortedError{}
	}
	return nil
}
func ThrowIfAbortedSignal(s *AbortSignal) error {
	if s == nil {
		return nil
	}
	return ThrowIfAborted(*s)
}
