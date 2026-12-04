package ai

import (
	"io"
	"sync"
)

const h2FrameHeaderLen = 9
const h2FrameGoAway = 0x7

// goAwayTracker scans HTTP/2 frames without decoding HPACK.
type goAwayTracker struct {
	header           [h2FrameHeaderLen]byte
	headerFilled     int
	payloadRemaining int
	trackingGoAway   bool
	goAwayPrefix     []byte
	lastGoAwayCode   *uint32
}

func (t *goAwayTracker) observe(chunk []byte) {
	rest := chunk
	for len(rest) > 0 {
		if t.headerFilled < h2FrameHeaderLen {
			n := min(len(rest), h2FrameHeaderLen-t.headerFilled)
			copy(t.header[t.headerFilled:], rest[:n])
			t.headerFilled += n
			rest = rest[n:]
			if t.headerFilled < h2FrameHeaderLen {
				return
			}
			frameType := t.header[3]
			streamID := uint32(t.header[5])<<24 | uint32(t.header[6])<<16 | uint32(t.header[7])<<8 | uint32(t.header[8])
			t.payloadRemaining = int(t.header[0])<<16 | int(t.header[1])<<8 | int(t.header[2])
			t.trackingGoAway = frameType == h2FrameGoAway && streamID&0x7fffffff == 0
			t.goAwayPrefix = t.goAwayPrefix[:0]
		}
		if t.payloadRemaining == 0 {
			t.headerFilled = 0
			continue
		}
		n := min(len(rest), t.payloadRemaining)
		if t.trackingGoAway && len(t.goAwayPrefix) < 8 {
			take := min(n, 8-len(t.goAwayPrefix))
			t.goAwayPrefix = append(t.goAwayPrefix, rest[:take]...)
			if len(t.goAwayPrefix) == 8 {
				code := uint32(t.goAwayPrefix[4])<<24 | uint32(t.goAwayPrefix[5])<<16 | uint32(t.goAwayPrefix[6])<<8 | uint32(t.goAwayPrefix[7])
				t.lastGoAwayCode = &code
			}
		}
		t.payloadRemaining -= n
		rest = rest[n:]
		if len(rest) == 0 {
			return
		}
		if t.payloadRemaining == 0 {
			t.headerFilled = 0
		}
	}
}

type goAwayObserver struct {
	mu      sync.Mutex
	tracker goAwayTracker
}

func (o *goAwayObserver) observe(chunk []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.tracker.observe(chunk)
}
func (o *goAwayObserver) lastCode() *uint32 {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.tracker.lastGoAwayCode == nil {
		return nil
	}
	v := *o.tracker.lastGoAwayCode
	return &v
}

type trackedReadWriteCloser struct {
	inner    io.ReadWriteCloser
	observer *goAwayObserver
}

func newTrackedReadWriteCloser(inner io.ReadWriteCloser) (*trackedReadWriteCloser, *goAwayObserver) {
	o := &goAwayObserver{}
	return &trackedReadWriteCloser{inner: inner, observer: o}, o
}
func (s *trackedReadWriteCloser) Read(p []byte) (int, error) {
	n, err := s.inner.Read(p)
	if n > 0 {
		s.observer.observe(p[:n])
	}
	return n, err
}
func (s *trackedReadWriteCloser) Write(p []byte) (int, error) { return s.inner.Write(p) }
func (s *trackedReadWriteCloser) Close() error                { return s.inner.Close() }
