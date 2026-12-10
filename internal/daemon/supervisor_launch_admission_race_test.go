package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/csmoke66/beehive/internal/db"
)

type blockedInitialLaunch struct {
	supervisorWorkerLaunchOperations
	spawnEntered   chan *ResidentWorker
	releaseSpawn   chan struct{}
	cleanupEntered chan struct{}
	releaseCleanup chan struct{}
}

func (o *blockedInitialLaunch) SpawnWorkerProcess(_ context.Context, resident *ResidentWorker, _ time.Time) (WorkerProcess, error) {
	o.spawnEntered <- resident
	<-o.releaseSpawn
	return nil, errors.New("synthetic spawn failure")
}

func (o *blockedInitialLaunch) AbandonLaunch(ctx context.Context, resident *ResidentWorker, process WorkerProcess) {
	close(o.cleanupEntered)
	<-o.releaseCleanup
	o.supervisorWorkerLaunchOperations.AbandonLaunch(ctx, resident, process)
}

func TestShutdownDrainsBlockedInitialLaunchThroughAbandonment(t *testing.T) {
	dir := t.TempDir()
	if _, err := db.OpenHome(dir); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
		if err != nil {
			t.Fatal(err)
		}
		ops := &blockedInitialLaunch{
			supervisorWorkerLaunchOperations: supervisorWorkerLaunchOperations{supervisor: supervisor},
			spawnEntered:                     make(chan *ResidentWorker), releaseSpawn: make(chan struct{}),
			cleanupEntered: make(chan struct{}), releaseCleanup: make(chan struct{}),
		}
		releaseSpawn := sync.OnceFunc(func() { close(ops.releaseSpawn) })
		releaseCleanup := sync.OnceFunc(func() { close(ops.releaseCleanup) })
		defer releaseSpawn()
		defer releaseCleanup()
		result := make(chan error, 1)
		go func() {
			if !supervisor.launchDrain.admit() {
				result <- errors.New("admission refused")
				return
			}
			defer supervisor.launchDrain.done()
			_, _, err := LaunchWorker(t.Context(), ops, WorkerCreateInput{}, nil)
			result <- err
		}()
		resident := <-ops.spawnEntered
		shutdownDone := make(chan struct{})
		go func() { supervisor.beginShutdown(); close(shutdownDone) }()
		synctest.Wait()
		supervisor.launchDrain.mu.Lock()
		closed, active := supervisor.launchDrain.closed, supervisor.launchDrain.active
		supervisor.launchDrain.mu.Unlock()
		if !closed || active != 1 {
			t.Fatalf("drain closed=%v active=%d", closed, active)
		}
		if got := supervisor.registry.List(); len(got) != 1 || got[0] != resident {
			t.Fatal("shutdown changed registry before launch settled")
		}
		if resident.DescriptorSnapshot().StopRequestedAt != nil {
			t.Fatal("shutdown tombstoned an unpublished launch")
		}
		select {
		case <-shutdownDone:
			t.Fatal("shutdown completed before launch settled")
		default:
		}
		releaseSpawn()
		<-ops.cleanupEntered
		synctest.Wait()
		supervisor.launchDrain.mu.Lock()
		active = supervisor.launchDrain.active
		supervisor.launchDrain.mu.Unlock()
		if active != 1 {
			t.Fatalf("cleanup was not held in admission: active=%d", active)
		}
		if got := supervisor.registry.List(); len(got) != 1 || got[0] != resident {
			t.Fatal("shutdown changed registry during abandonment")
		}
		select {
		case <-shutdownDone:
			t.Fatal("shutdown completed during abandonment")
		default:
		}
		releaseCleanup()
		if err := <-result; err == nil || err.Error() != "synthetic spawn failure" {
			t.Fatalf("launch result: %v", err)
		}
		<-shutdownDone
		if got := supervisor.registry.List(); len(got) != 0 {
			t.Fatalf("registry after cleanup: %v", got)
		}
	})
}

func TestLaunchWorkerRejectsAfterAdmissionClosed(t *testing.T) {
	dir := t.TempDir()
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	supervisor.launchDrain.closeAndWait()
	_, _, err = supervisor.launchWorker(t.Context(), nil, nil, RosterFamilySeedRegistration)
	if err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Fatalf("closed admission: %v", err)
	}
	if got := supervisor.registry.List(); len(got) != 0 {
		t.Fatalf("closed admission registered %d workers", len(got))
	}
}
