package core

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
)

// Run with -race: activity requests can overlap kernel writer replacement.
func TestBashActivityConcurrentWriterReplacement(t *testing.T) {
	m := NewReplKernelManager(KernelManagerOptions{})
	i := m.inner
	i.guarded.lifecycle.transition(lifecycleRunningValue())
	writer := func(frame json.RawMessage) error {
		var request struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(frame, &request); err != nil {
			return err
		}
		i.handleDone(request.ID, json.RawMessage(`{"status":"ok"}`))
		return nil
	}
	i.writeProtocolFrame = writer
	start := make(chan struct{})
	errors := make(chan error, 1)
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		<-start
		for n := 0; n < 1000; n++ {
			if _, err := m.bashActivity("list", nil, 0); err != nil {
				errors <- fmt.Errorf("activity %d: %w", n, err)
				return
			}
		}
	}()
	go func() {
		defer workers.Done()
		<-start
		for n := 0; n < 1000; n++ {
			i.guardedMu.Lock()
			i.writeProtocolFrame = writer
			i.guardedMu.Unlock()
		}
	}()
	close(start)
	workers.Wait()
	close(errors)
	for err := range errors {
		t.Error(err)
	}
}
