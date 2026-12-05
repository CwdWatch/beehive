package daemon

import "testing"

func TestClearAutoCompactionAbortPreservesNewerRun(t *testing.T) {
	engine := &AgentSessionEngine{}
	oldCancelled, currentCancelled := false, false
	old := engine.SetAutoCompactionAbort(func() { oldCancelled = true })
	engine.SetAutoCompactionAbort(func() { currentCancelled = true })
	engine.clearAutoCompactionAbort(old)
	engine.AbortAutoCompaction()
	if oldCancelled {
		t.Fatal("stale controller was cancelled")
	}
	if !currentCancelled {
		t.Fatal("clearing stale controller removed the current run")
	}
}
