package daemon

import (
	"sync"
	"testing"
)

func TestBroadcastEligibilityConcurrentDescriptorUpdate(t *testing.T) {
	registry := NewSessionRegistry()
	resident := &ResidentWorker{WorkerID: "one", Descriptor: WorkerDescriptor{Lifecycle: "ready"}, route: WorkerRouteState{Connected: true}}
	registry.Insert(resident)
	registry.Insert(&ResidentWorker{WorkerID: "two", Descriptor: WorkerDescriptor{Lifecycle: "ready"}, route: WorkerRouteState{Connected: true}})
	s := &Supervisor{registry: registry}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			if err := resident.UpdateDescriptor(func(d *WorkerDescriptor) error { d.ConsecutiveFailures++; return nil }, func(string, WorkerDescriptor) error { return nil }); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			s.LiveWorkersInCreationOrder()
		}
	}()
	wg.Wait()
}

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
