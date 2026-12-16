package daemon

import (
	"runtime"
	"testing"
)

func TestBackgroundBashSettlementRequestsRosterRefreshWithoutNotice(t *testing.T) {
	engine := &AgentSessionEngine{}
	worker := &Worker{Engine: engine, rosterPushes: NewRosterPushQueue()}
	defer runtime.KeepAlive(worker)
	worker.installWorkerEngineWiring(engine)
	settled := engine.WorkerCallbacks().BashSettled
	if settled == nil {
		t.Fatal("no callback for background bash settlement")
	}
	settled()
	if !worker.rosterPushes.Pending() {
		t.Fatal("settlement without a completion notice left the roster stale")
	}
	worker.rosterPushes.Next(nil)
	worker.replacementGeneration.Add(1)
	settled()
	if worker.rosterPushes.Pending() {
		t.Fatal("replaced session requested a roster refresh")
	}
}
