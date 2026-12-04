package core

import (
	"sync"
	"time"
)

type RequestTimingOutcome string

const (
	RequestTimingDone    RequestTimingOutcome = "done"
	RequestTimingAborted RequestTimingOutcome = "aborted"
	RequestTimingFailed  RequestTimingOutcome = "failed"
)

type RequestTimingClock struct {
	mu                                sync.Mutex
	start                             time.Time
	sent, firstByte, firstToken, done time.Time
	log                               RequestTimingLog
	fields                            map[string]any
	emitted                           bool
}

func NewRequestTimingClock(log RequestTimingLog, identity map[string]any) *RequestTimingClock {
	return &RequestTimingClock{start: time.Now(), log: log, fields: identity}
}
func (c *RequestTimingClock) MarkRequestSent() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sent.IsZero() {
		c.sent = time.Now()
		c.emit("request-sent", c.start, c.sent)
	}
}
func (c *RequestTimingClock) MarkFirstByte() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.firstByte.IsZero() {
		c.firstByte = time.Now()
		from := c.sent
		if from.IsZero() {
			from = c.start
		}
		c.emit("first-byte", from, c.firstByte)
	}
}
func (c *RequestTimingClock) MarkFirstToken() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.firstToken.IsZero() {
		c.firstToken = time.Now()
		from := c.firstByte
		if from.IsZero() {
			from = c.sent
		}
		if from.IsZero() {
			from = c.start
		}
		c.emit("first-token", from, c.firstToken)
	}
}
func (c *RequestTimingClock) Finish(outcome RequestTimingOutcome) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.done.IsZero() {
		return
	}
	c.done = time.Now()
	if c.emitted {
		return
	}
	c.emitted = true
	f := map[string]any{"outcome": string(outcome), "totalMs": float64(c.done.Sub(c.start).Microseconds()) / 1000}
	for k, v := range c.fields {
		f[k] = v
	}
	c.log.Info("request timing summary", f)
}
func (c *RequestTimingClock) emit(phase string, from, to time.Time) {
	f := map[string]any{"phase": phase, "phaseMs": float64(to.Sub(from).Microseconds()) / 1000, "totalMs": float64(to.Sub(c.start).Microseconds()) / 1000}
	for k, v := range c.fields {
		f[k] = v
	}
	c.log.Info("request timing", f)
}
