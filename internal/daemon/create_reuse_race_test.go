package daemon

import (
	"sync"
	"testing"
)

func TestClassifyReuseConcurrentDescriptorUpdate(t *testing.T) {
	worker := NewResidentWorker("worker", WorkerDescriptor{Lifecycle: "ready"}, "")
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			worker.MarkIdentityQuarantined()
			worker.ClearIdentityQuarantine()
			if err := worker.UpdateDescriptor(func(d *WorkerDescriptor) error { d.ConsecutiveFailures++; return nil }, func(string, WorkerDescriptor) error { return nil }); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			ClassifyReuseCandidates([]*ResidentWorker{worker}, nil)
		}
	}()
	wg.Wait()
}
