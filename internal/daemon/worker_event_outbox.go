package daemon

import "sync"

// sessionEventOutbox delivers frames in their append order without holding up the session loop.
type sessionEventOutbox struct {
	mu      sync.Mutex
	pending []OutboundFrame
	running bool
	send    func(OutboundFrame)
}

func newSessionEventOutbox(send func(OutboundFrame)) *sessionEventOutbox {
	return &sessionEventOutbox{send: send}
}

func (o *sessionEventOutbox) append(frame OutboundFrame) {
	frame.Payload = append([]byte(nil), frame.Payload...)
	o.mu.Lock()
	o.pending = append(o.pending, frame)
	if !o.running {
		o.running = true
		go o.drain()
	}
	o.mu.Unlock()
}

func (o *sessionEventOutbox) drain() {
	for {
		o.mu.Lock()
		if len(o.pending) == 0 {
			o.running = false
			o.mu.Unlock()
			return
		}
		pending := o.pending
		o.pending = nil
		o.mu.Unlock()
		for _, frame := range pending {
			o.send(frame)
		}
	}
}

// enqueueSessionEventLocked flushes any parked stream update, then sequences and
// queues the event. The caller must own the session loop or the legacy core lock.
func (w *Worker) enqueueSessionEventLocked(session *SessionCore, event []byte) error {
	if session == nil || w.Events == nil {
		return nil
	}
	if _, err := w.flushSessionStreamLocked(session); err != nil {
		return err
	}
	return w.appendSequencedSessionEventLocked(session, event)
}

func (w *Worker) flushSessionStreamLocked(session *SessionCore) (bool, error) {
	if session == nil || w.Events == nil || w.activeCoalescer == nil {
		return true, nil
	}
	event, open, err := w.activeCoalescer.takePending()
	if err != nil {
		return open, err
	}
	if len(event) > 0 {
		return open, w.appendSequencedSessionEventLocked(session, event)
	}
	return open, nil
}

func (w *Worker) appendSequencedSessionEventLocked(session *SessionCore, event []byte) error {
	payload, err := session.SessionEventPayload(event)
	if err != nil {
		return err
	}
	if w.eventOutbox == nil {
		w.eventOutbox = newSessionEventOutbox(w.Events.Send)
	}
	w.eventOutbox.append(SessionEventFrame(payload))
	return nil
}
