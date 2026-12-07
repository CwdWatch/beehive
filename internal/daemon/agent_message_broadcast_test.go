package daemon

import "testing"

func TestLiveWorkersInCreationOrderMatchesBroadcastEligibility(t *testing.T) {
	registry := NewSessionRegistry()
	late := &ResidentWorker{WorkerID: "late", Descriptor: WorkerDescriptor{Lifecycle: "ready", CreatedAt: "2026-01-02T00:00:00Z"}, spawnedAtMillis: 10, route: WorkerRouteState{Connected: true}}
	early := &ResidentWorker{WorkerID: "early", Descriptor: WorkerDescriptor{Lifecycle: "ready", CreatedAt: "2026-01-01T00:00:00Z"}, spawnedAtMillis: 20, route: WorkerRouteState{Connected: true}}
	stopping := &ResidentWorker{WorkerID: "stopping", Descriptor: WorkerDescriptor{Lifecycle: "ready"}, spawnedAtMillis: 5, route: WorkerRouteState{Connected: true, End: WorkerStopping}}
	registry.Insert(late)
	registry.Insert(early)
	registry.Insert(stopping)
	s := &Supervisor{registry: registry}
	rows := s.LiveWorkersInCreationOrder()
	if len(rows) != 2 || rows[0] != early || rows[1] != late {
		t.Fatalf("unexpected live broadcast order: %#v", rows)
	}
}
