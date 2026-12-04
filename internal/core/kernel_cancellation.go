package core

import "context"

type AbortSignal struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func NewAbortSignal() *AbortSignal {
	ctx, cancel := context.WithCancel(context.Background())
	return &AbortSignal{ctx, cancel}
}
func AbortSignalFromContext(ctx context.Context) *AbortSignal {
	return &AbortSignal{ctx: ctx, cancel: func() {}}
}
func AbortedSignal() *AbortSignal { s := NewAbortSignal(); s.Abort(); return s }
func (s *AbortSignal) Abort() {
	if s != nil && s.cancel != nil {
		s.cancel()
	}
}
func (s *AbortSignal) IsAborted() bool { return s != nil && s.ctx.Err() != nil }
func (s *AbortSignal) Cancelled() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.ctx.Done()
}
func AbortSignalIsActive(s *AbortSignal) bool { return s == nil || !s.IsAborted() }
func AnyAbortSignal(sources []*AbortSignal) *AbortSignal {
	live := []*AbortSignal{}
	for _, s := range sources {
		if s != nil {
			live = append(live, s)
		}
	}
	if len(live) == 0 {
		return nil
	}
	merged := NewAbortSignal()
	for _, s := range live {
		go func(source *AbortSignal) {
			select {
			case <-source.Cancelled():
				merged.Abort()
			case <-merged.Cancelled():
			}
		}(s)
	}
	return merged
}
func mergeSignals(caller, timeout *AbortSignal) *AbortSignal {
	if caller == nil {
		return timeout
	}
	if timeout == nil {
		return caller
	}
	if caller.IsAborted() {
		return caller
	}
	if timeout.IsAborted() {
		return timeout
	}
	return AnyAbortSignal([]*AbortSignal{caller, timeout})
}
