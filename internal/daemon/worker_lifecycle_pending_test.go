package daemon

import "testing"

func TestOutstandingBackgroundJobsIgnoresPendingBuild(t *testing.T) {
	calls := 0
	engine := &AgentSessionEngine{coreState: CoreSessionState{
		state: coreBuilt, building: true,
		handles: &BuiltHandles{BackgroundBashProbe: func() int { calls++; return 2 }},
	}}
	engine.publishCoreStateLocked()
	worker := &Worker{Engine: engine, Core: &SessionCore{}}
	if got := worker.OutstandingBackgroundJobs(); got != 0 || calls != 0 {
		t.Fatalf("pending build: got %d jobs and %d probe calls, want 0 and 0", got, calls)
	}
	engine.stateMu.Lock()
	engine.coreState.building = false
	engine.publishCoreStateLocked()
	engine.stateMu.Unlock()
	if got := worker.OutstandingBackgroundJobs(); got != 2 || calls != 1 {
		t.Fatalf("published build: got %d jobs and %d probe calls, want 2 and 1", got, calls)
	}
}
