package daemon

import (
	"context"
	"testing"
)

func TestIdleGateWaitAndLifecycleClassification(t *testing.T) {
	gate := NewIdleGate()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if gate.Wait(ctx) {
		t.Fatal("cancelled wait succeeded")
	}
	gate.SetIdle(true)
	if !gate.Wait(context.Background()) {
		t.Fatal("idle wait failed")
	}
	if activeLifecycle("subagent", true, false) != "live" || activeLifecycle("top-level", true, true) != "live" || activeLifecycle("top-level", true, false) != "draft" {
		t.Fatal("unexpected lifecycle classification")
	}
}
