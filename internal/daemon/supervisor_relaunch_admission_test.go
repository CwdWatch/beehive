package daemon

import (
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestRelaunchRejectsStoppedOrShuttingDownBeforeMutation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(*Supervisor, *ResidentWorker)
	}{
		{"shutdown", func(s *Supervisor, _ *ResidentWorker) { s.shuttingDown.Store(true) }},
		{"closed launch admission", func(s *Supervisor, _ *ResidentWorker) { s.launchDrain.closeAndWait() }},
		{"stop requested", func(_ *Supervisor, w *ResidentWorker) { w.Transition(RequestStop) }},
		{"retired", func(_ *Supervisor, w *ResidentWorker) { w.Transition(GiveUp) }},
		{"durable stop", func(_ *Supervisor, w *ResidentWorker) { stamp := "stopped"; w.Descriptor.StopRequestedAt = &stamp }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := testDescriptorDir(t)
			path := filepath.Join(dir, "worker.json")
			w := NewResidentWorker("worker", WorkerDescriptor{WorkerID: "worker", Lifecycle: "ready"}, path)
			s := &Supervisor{descriptorDir: dir, options: SupervisorOptions{AgentDir: dir}}
			tc.prepare(s, w)
			descriptor, route := w.DescriptorSnapshot(), w.RouteState()
			child, err := s.relaunchWorker(t.Context(), w)
			if err == nil || child != nil {
				t.Fatalf("replacement admitted: child=%v err=%v", child, err)
			}
			if !reflect.DeepEqual(w.DescriptorSnapshot(), descriptor) || w.RouteState() != route {
				t.Fatal("rejected replacement changed worker state")
			}
			if _, err := workerdescriptors.Read(path); !os.IsNotExist(err) {
				t.Fatalf("rejected replacement wrote descriptor: %v", err)
			}
		})
	}
}
