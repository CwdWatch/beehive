package daemon

import (
	"sync"
	"sync/atomic"
	"time"
)

func (w *Worker) waitConnectionFlush(gate uint64, budget time.Duration) bool {
	w.clientMu.Lock()
	sinks := make([]*ConnectionSink, 0, len(w.connectionSinks))
	for _, sink := range w.connectionSinks {
		sinks = append(sinks, sink)
	}
	w.clientMu.Unlock()
	var failed atomic.Bool
	var wait sync.WaitGroup
	deadline := time.Now().Add(budget)
	for _, sink := range sinks {
		wait.Add(1)
		go func(sink *ConnectionSink) {
			defer wait.Done()
			if !sink.WaitFlushedFor(gate, time.Until(deadline)) {
				failed.Store(true)
			}
		}(sink)
	}
	done := make(chan struct{})
	go func() { wait.Wait(); close(done) }()
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case <-done:
		return !failed.Load()
	case <-timer.C:
		return false
	}
}
