package daemon

import "sync"

// admissionDrain fences worker publication against the terminal registry snapshot.
// An admission remains active until publication or cleanup is complete.
type admissionDrain struct {
	mu      sync.Mutex
	closed  bool
	active  int
	drained chan struct{}
}

func (d *admissionDrain) admit() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return false
	}
	d.active++
	return true
}

func (d *admissionDrain) done() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.active--
	if d.closed && d.active == 0 && d.drained != nil {
		close(d.drained)
	}
}

func (d *admissionDrain) closeAndWait() {
	d.mu.Lock()
	d.closed = true
	if d.active == 0 {
		d.mu.Unlock()
		return
	}
	if d.drained == nil {
		d.drained = make(chan struct{})
	}
	drained := d.drained
	d.mu.Unlock()
	<-drained
}
