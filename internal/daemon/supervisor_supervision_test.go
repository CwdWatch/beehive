package daemon

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"testing/synctest"
	"time"
)

func TestSupervisorIsShuttingDownReflectsTeardownFlag(t *testing.T) {
	s := &Supervisor{}
	if s.IsShuttingDown() {
		t.Fatal("new supervisor reports shutdown")
	}
	s.shuttingDown.Store(true)
	if !s.IsShuttingDown() {
		t.Fatal("shutdown flag was not reported")
	}
}

func TestMonitorExitDecisionUsesConfiguredRestartBackoff(t *testing.T) {
	t.Setenv(RestartBackoffEnv, " 17 ")
	worker := NewResidentWorker("worker", WorkerDescriptor{ConsecutiveFailures: 1}, "")
	epoch := worker.monitorGeneration.Claim()
	got := (&Supervisor{}).monitorExitDecision(worker, epoch)
	want := WorkerExitDecision{Action: WorkerExitRestart, Failure: SupervisionFailure{Consecutive: 2, BackoffMS: 34}}
	if got != want {
		t.Fatalf("monitor exit decision = %+v, want %+v", got, want)
	}
}

func TestRecordWorkerFailureResetsStableWorkerAndCapsCrashLoop(t *testing.T) {
	stable := RecordWorkerFailure(4, 1_000, 31_000, "")
	if stable.Consecutive != 1 || stable.GiveUp || stable.BackoffMS != BaseRestartBackoffMS {
		t.Fatalf("stable failure: %+v", stable)
	}
	fast := RecordWorkerFailure(MaxConsecutiveFailures, 40_000, 40_001, "")
	if fast.Consecutive != MaxConsecutiveFailures+1 || !fast.GiveUp || fast.BackoffMS != RestartBackoffMS(fast.Consecutive, "") {
		t.Fatalf("crash loop: %+v", fast)
	}
}

func TestDecideWorkerExitOrdersStopAndGenerationFencesBeforeRestart(t *testing.T) {
	if got := DecideWorkerExit(WorkerExitInput{StopRequested: true}, 0, 1, 2, ""); got.Action != WorkerExitIntentional || got.Failure.Consecutive != 0 {
		t.Fatalf("intentional: %+v", got)
	}
	if got := DecideWorkerExit(WorkerExitInput{MonitorSuperseded: true}, 0, 1, 2, ""); got.Action != WorkerExitSuperseded || got.Failure.Consecutive != 0 {
		t.Fatalf("superseded: %+v", got)
	}
	if got := DecideWorkerExit(WorkerExitInput{}, 0, 1, 2, ""); got.Action != WorkerExitRestart || got.Failure.Consecutive != 1 {
		t.Fatalf("restart: %+v", got)
	}
}

type watchOpsFake struct {
	calls                []string
	delay                time.Duration
	relaunchErr          error
	beforeRelaunchReturn func()
}

func (f *watchOpsFake) FinishIntentionalWorkerExit(context.Context, *ResidentWorker, uint64) {}
func (f *watchOpsFake) NoteWorkerExited(x string)                                            { f.calls = append(f.calls, "exit:"+x) }
func (f *watchOpsFake) CloseChildrenOfDeadParent(context.Context, *ResidentWorker) {
	f.calls = append(f.calls, "close-children")
}
func (f *watchOpsFake) PersistFailureCount(_ *ResidentWorker, n uint32) {
	f.calls = append(f.calls, fmt.Sprintf("failures:%d", n))
}
func (f *watchOpsFake) GiveUpWorker(context.Context, *ResidentWorker) {
	f.calls = append(f.calls, "give-up")
}
func (f *watchOpsFake) RestartDelay(uint64) time.Duration { return f.delay }
func (f *watchOpsFake) RelaunchWorker(context.Context, *ResidentWorker) (WorkerProcess, error) {
	f.calls = append(f.calls, "relaunch")
	if f.beforeRelaunchReturn != nil {
		f.beforeRelaunchReturn()
	}
	return nil, f.relaunchErr
}
func (f *watchOpsFake) ContinueWorkerMonitor(*ResidentWorker, WorkerProcess, uint64) {
	f.calls = append(f.calls, "monitor")
}
func (f *watchOpsFake) LogWorkerFailure(string) { f.calls = append(f.calls, "log") }

func TestHandleWorkerExitFencesAndOrdersCrashRecovery(t *testing.T) {
	f := &watchOpsFake{}
	resident := &ResidentWorker{}
	epoch := resident.monitorGeneration.Claim()
	HandleWorkerExit(context.Background(), f, resident, epoch, WorkerExitDecision{Action: WorkerExitSuperseded})
	if len(f.calls) != 0 {
		t.Fatalf("superseded monitor had effects: %v", f.calls)
	}
	decision := WorkerExitDecision{Action: WorkerExitRestart, Failure: SupervisionFailure{Consecutive: 2, BackoffMS: 500}}
	HandleWorkerExit(context.Background(), f, resident, epoch, decision)
	want := []string{"close-children", "failures:2", "relaunch", "monitor"}
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %v want %v", f.calls, want)
	}
}

func TestSupersededRelaunchFailureLeavesReplacementMonitorAlone(t *testing.T) {
	worker := &ResidentWorker{}
	epoch := worker.monitorGeneration.Claim()
	ops := &watchOpsFake{
		relaunchErr: errors.New("spawn failed"),
		beforeRelaunchReturn: func() {
			worker.monitorGeneration.Claim()
			worker.MarkSpawnedAt(123)
		},
	}
	decision := WorkerExitDecision{Action: WorkerExitRestart, Failure: SupervisionFailure{Consecutive: 1}}
	HandleWorkerExit(t.Context(), ops, worker, epoch, decision)
	want := []string{"close-children", "failures:1", "relaunch"}
	if !reflect.DeepEqual(ops.calls, want) || worker.SpawnedAtMillis() != 123 {
		t.Fatalf("obsolete relaunch touched its replacement: calls %v, spawn time %d", ops.calls, worker.SpawnedAtMillis())
	}
}

func TestFailedRelaunchDoesNotReuseStablePredecessorLifetime(t *testing.T) {
	worker := &ResidentWorker{}
	worker.MarkSpawnedAt(1)
	epoch := worker.monitorGeneration.Claim()
	ops := &watchOpsFake{relaunchErr: errors.New("spawn failed")}
	first := DecideWorkerExit(WorkerExitInput{}, 0, worker.SpawnedAtMillis(), StableLifetimeMS+1, "")
	HandleWorkerExit(t.Context(), ops, worker, epoch, first)
	next := DecideWorkerExit(WorkerExitInput{}, first.Failure.Consecutive, worker.SpawnedAtMillis(), StableLifetimeMS+2, "")
	if next.Failure.Consecutive != 2 {
		t.Fatalf("failed replacement has %d consecutive failures, want 2", next.Failure.Consecutive)
	}
}

func TestWorkerExitDoesNotRelaunchAfterMonitorIsSupersededDuringBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &watchOpsFake{delay: time.Second}
		worker := &ResidentWorker{}
		epoch := worker.monitorGeneration.Claim()
		decision := WorkerExitDecision{Action: WorkerExitRestart, Failure: SupervisionFailure{Consecutive: 1}}
		go HandleWorkerExit(t.Context(), f, worker, epoch, decision)
		synctest.Wait()
		worker.monitorGeneration.Claim()
		time.Sleep(f.delay)
		synctest.Wait()
		want := []string{"close-children", "failures:1"}
		if !reflect.DeepEqual(f.calls, want) {
			t.Fatalf("calls %v, want %v", f.calls, want)
		}
	})
}

type processFake struct {
	calls   *[]string
	killErr error
}

func (p processFake) ID() uint32  { return 14 }
func (p processFake) Kill() error { *p.calls = append(*p.calls, "kill"); return p.killErr }
func TestSpawnedWorkerKeepsAndReapsItsProcessGeneration(t *testing.T) {
	path := "/journal"
	zero := OrphanGenerationFromDescriptor(0, &path)
	if zero == nil || zero.PID != 0 || zero.Path != path {
		t.Fatalf("zero-pid descriptor generation = %#v, want preserved PID/path", zero)
	}
	if OrphanGenerationFromDescriptor(uint64(^uint32(0))+1, &path) != nil || OrphanGenerationFromDescriptor(1, nil) != nil {
		t.Fatal("invalid process identity accepted")
	}
	generation := OrphanGenerationFromDescriptor(14, &path)
	calls := []string{}
	worker := SpawnedWorker{Child: processFake{calls: &calls}, Orphan: generation, Reap: func(gotPath string, pid uint32) { calls = append(calls, fmt.Sprintf("reap:%d:%s", pid, gotPath)) }}
	if err := worker.Kill(); err != nil {
		t.Fatal(err)
	}
	want := []string{"kill", "reap:14:/journal"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls %v want %v", calls, want)
	}
}
