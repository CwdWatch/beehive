package daemon

import "sync"

// KernelNoticeSink forwards a completion or factory-progress notice to the worker queue.
type KernelNoticeSink func(any) error

// BashConsumedSink forwards kernel acknowledgements for consumed bash output.
type BashConsumedSink func(any) error

// KernelNoticeSinks keeps the optional queue seams installed before session construction.
type KernelNoticeSinks struct {
	mu       sync.RWMutex
	notice   KernelNoticeSink
	consumed BashConsumedSink
}

// SetKernelNoticeSinks installs both notice lanes atomically.
func (s *KernelNoticeSinks) SetKernelNoticeSinks(notice KernelNoticeSink, consumed BashConsumedSink) {
	s.mu.Lock()
	s.notice, s.consumed = notice, consumed
	s.mu.Unlock()
}

// Registered reports whether both notice lanes are configured.
func (s *KernelNoticeSinks) Registered() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.notice != nil && s.consumed != nil
}

// Dispatch forwards a notice only when both worker queue seams are installed.
func (s *KernelNoticeSinks) Dispatch(notice any) error {
	s.mu.RLock()
	sink, ack := s.notice, s.consumed
	s.mu.RUnlock()
	if sink == nil || ack == nil {
		return nil
	}
	if err := sink(notice); err != nil {
		return err
	}
	return ack(notice)
}
