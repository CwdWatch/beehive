package core

import (
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"
)

func TestKernelTeardownReleasesPendingActivity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewReplKernelManager(KernelManagerOptions{})
		m.inner.guarded.lifecycle.transition(lifecycleRunningValue())
		written := make(chan struct{}, 3)
		m.inner.writeProtocolFrame = func(json.RawMessage) error {
			written <- struct{}{}
			return nil
		}
		bashDone := make(chan error, 1)
		factoryDone := make(chan error, 1)
		mcpDone := make(chan []json.RawMessage, 1)
		go func() { _, err := m.bashActivity("list", nil, 0); bashDone <- err }()
		go func() { _, err := m.factoryActivity("status", nil, nil, nil); factoryDone <- err }()
		go func() { mcpDone <- m.mcpToolListing([]string{"test"}, 100) }()
		<-written
		<-written
		<-written
		synctest.Wait()
		m.Kill()
		synctest.Wait()
		for name, done := range map[string]<-chan error{"bash": bashDone, "factory": factoryDone} {
			select {
			case err := <-done:
				if err == nil {
					t.Errorf("%s activity succeeded after teardown", name)
				}
			default:
				t.Errorf("%s activity still pending after teardown", name)
			}
		}
		select {
		case tools := <-mcpDone:
			if len(tools) != 0 {
				t.Errorf("MCP listing returned tools after teardown: %v", tools)
			}
		default:
			t.Error("MCP listing still pending after teardown")
		}
		// Let the baseline timeouts drain any calls that did not settle on teardown.
		time.Sleep(6 * time.Second)
	})
}
