package daemon

import (
	"context"
	"testing"
)

func TestReplacementIdentityClearsPreviousChildScript(t *testing.T) {
	engine := &AgentSessionEngine{lifecycle: &EngineLifecycle{}, config: AgentEngineConfig{AgentDir: t.TempDir()}}
	script := "fixture-script"
	if err := engine.ConfigureRLMIdentity(RlmSessionIdentity{ChildScript: &script}); err != nil {
		t.Fatal(err)
	}
	if got := engine.BuildWiring().ChildScript; got == nil || *got != script {
		t.Fatalf("initial child script = %v", got)
	}
	if err := engine.ConfigureRLMIdentity(RlmSessionIdentity{}); err != nil {
		t.Fatal(err)
	}
	if got := engine.BuildWiring().ChildScript; got != nil {
		t.Fatalf("scriptless replacement inherited %q", *got)
	}
}

func TestAbortCompactionCancelsManualAndAutomaticRuns(t *testing.T) {
	engine := &AgentSessionEngine{}
	manualCtx, cancelManual := context.WithCancel(context.Background())
	defer cancelManual()
	manual := engine.SetManualCompactionAbort(cancelManual)
	defer engine.clearManualCompactionAbort(manual)
	autoCtx, cancelAuto := context.WithCancel(context.Background())
	defer cancelAuto()
	engine.wiringMu.Lock()
	engine.autoCompactionAbort = &autoCompactionAbortController{cancel: cancelAuto}
	engine.wiringMu.Unlock()

	if !engine.AbortCompaction() {
		t.Fatal("active compaction was not reported")
	}
	for name, ctx := range map[string]context.Context{"manual": manualCtx, "automatic": autoCtx} {
		select {
		case <-ctx.Done():
		default:
			t.Errorf("%s compaction was not cancelled", name)
		}
	}
}

func TestWaitForChildSettleReturnsContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := (&AgentSessionEngine{}).WaitForChildSettle(ctx); err == nil {
		t.Fatal("expected context cancellation")
	}
}
