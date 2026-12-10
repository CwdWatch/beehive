package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestWorkerSpawnSnapshotUsesFreshGeneration(t *testing.T) {
	oldJournal, oldInstance := "/old/journal", "old-instance"
	d := WorkerDescriptor{WorkerID: "worker", SocketPath: "/worker.sock", AuthenticationToken: "token", RootActiveSessionID: "root", OrphanProcessJournalPath: &oldJournal, WorkerInstanceID: &oldInstance, CreateCommand: WorkerCreateCommand{Rest: map[string]json.RawMessage{"cwd": json.RawMessage(`"/work"`), "env": json.RawMessage(`{"HERDR_PANE_ID":"durable"}`)}}}
	w := NewResidentWorker("worker", d, "/descriptors/worker.json")
	s := &Supervisor{options: SupervisorOptions{AgentDir: "/agent", SocketPath: "/supervisor.sock"}, descriptorDir: "/descriptors"}
	first, err := s.WorkerSpawnSnapshot(t.Context(), w)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.WorkerSpawnSnapshot(t.Context(), w)
	if err != nil {
		t.Fatal(err)
	}
	if first.OrphanProcessJournalPath == "" || first.OrphanProcessJournalPath == oldJournal || first.OrphanProcessJournalPath == second.OrphanProcessJournalPath || first.InternalEnvironment[core.OrphanProcessJournalEnv] != first.OrphanProcessJournalPath {
		t.Fatalf("orphan generation mismatch: %#v %#v", first, second)
	}
	if first.InternalEnvironment[WorkerInstanceIDEnv] == "" || first.InternalEnvironment[WorkerInstanceIDEnv] == oldInstance || first.InternalEnvironment[WorkerInstanceIDEnv] == second.InternalEnvironment[WorkerInstanceIDEnv] {
		t.Fatalf("instance generation mismatch: %#v %#v", first.InternalEnvironment, second.InternalEnvironment)
	}
}

func TestSpawnPublicationCannotOverwriteStopTombstone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.json")
	worker := NewResidentWorker("worker", WorkerDescriptor{PID: 11, SessionFile: "saved.jsonl"}, path)
	s := &Supervisor{}
	spawn := workerProcessDescriptor(worker.DescriptorSnapshot())
	spawn.PID = 22
	spawn.Lifecycle = "starting"
	if err := s.PersistStopTombstone(t.Context(), worker); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PublishSpawnedWorkerDescriptor(t.Context(), worker, spawn, WorkerSpawnSynced, nil); err == nil {
		t.Fatal("spawn publication accepted a stopped worker")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) || worker.DescriptorSnapshot().PID != 11 {
		t.Fatal("spawn publication overwrote the stopped worker's identity")
	}
}

func TestKillingSpawnedWorkerReapsItsOrphanJournal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	path := filepath.Join(home, "daemon-workers", "orphans.jsonl")
	command := exec.Command("sleep", "60")
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	child := newOperatingSystemWorker(command, uint32(command.Process.Pid))
	t.Cleanup(func() { _ = command.Process.Kill(); _ = child.Wait() })
	d, key, err := openJournalDB(testJournalHome(t), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.Exec("INSERT INTO journals_orphans VALUES(?,?,?,?)", key, child.pid, 123, `{"pid":123,"active":false}`); err != nil {
		t.Fatal(err)
	}
	process := &SpawnedWorker{Child: child, Orphan: OrphanGenerationFromDescriptor(uint64(child.pid), &path), Reap: func(path string, pid uint32) { core.ReapWorkerOrphanProcesses(home, path, int(pid)) }}
	if err = process.Kill(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = d.QueryRow("SELECT count(*) FROM journals_orphans WHERE journal=?", key).Scan(&count); err != nil || count != 0 {
		t.Fatalf("orphan rows=%d err=%v", count, err)
	}
}

func TestSpawnedWorkerCrashReapsItsOrphanJournal(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	path := filepath.Join(dir, "orphans.jsonl")
	command := exec.Command("sh", "-c", "exit 7")
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	child := newOperatingSystemWorker(command, uint32(command.Process.Pid))
	seedOrphanForReaping(t, path, int(child.pid))
	process := &SpawnedWorker{Child: child, Orphan: OrphanGenerationFromDescriptor(uint64(child.pid), &path)}
	worker := NewResidentWorker("worker", WorkerDescriptor{PID: uint64(child.pid)}, "")
	supervisor := &Supervisor{options: SupervisorOptions{AgentDir: dir}, log: NewRotatingLog(filepath.Join(dir, "daemon.log"))}
	supervisor.shuttingDown.Store(true)
	synctest.Test(t, func(t *testing.T) {
		supervisor.ArmWorkerMonitor(worker, process)
	})
	assertOrphanReaped(t, path)
}

func TestAdoptedWorkerExitReapsItsOrphanJournal(t *testing.T) {
	// This positive PID is beyond the native allocation range. Use an empty
	// journal so the test never signals any process.
	const pid = 1 << 30
	if alive, err := IsProcessAlive(pid); alive || err != nil {
		t.Skipf("fixture PID is not known to be dead: alive=%t, error=%v", alive, err)
	}
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	path := filepath.Join(dir, "orphans.jsonl")
	seedOrphanForReaping(t, path, pid)
	worker := NewResidentWorker("worker", WorkerDescriptor{PID: pid, OrphanProcessJournalPath: &path}, "")
	supervisor := &Supervisor{options: SupervisorOptions{AgentDir: dir}, log: NewRotatingLog(filepath.Join(dir, "daemon.log"))}
	supervisor.shuttingDown.Store(true)
	synctest.Test(t, func(t *testing.T) {
		supervisor.spawnMonitor(worker, nil, pid, OrphanGenerationFromDescriptor(pid, &path))
		synctest.Wait()
	})
	assertOrphanReaped(t, path)
}

func seedOrphanForReaping(t *testing.T, path string, owner int) {
	t.Helper()
	d, key, err := openJournalDB(testJournalHome(t), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.Exec("INSERT INTO journals_orphans VALUES(?,?,?,?)", key, owner, 123, `{"pid":123,"active":false}`); err != nil {
		t.Fatal(err)
	}
}
func assertOrphanReaped(t *testing.T, path string) {
	t.Helper()
	d, key, err := openJournalDB(testJournalHome(t), path)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err = d.QueryRow("SELECT count(*) FROM journals_orphans WHERE journal=?", key).Scan(&count); err != nil || count != 0 {
		t.Fatalf("orphan rows=%d err=%v", count, err)
	}
}

func TestGracefulRetirementKeepsUnfinishedArchiveTombstone(t *testing.T) {
	const pid = 1 << 30
	if alive, err := IsProcessAlive(pid); alive || err != nil {
		t.Skipf("fixture PID is not known to be dead: alive=%t, error=%v", alive, err)
	}
	for _, policy := range []stopRetirementPolicy{retireGracefulStop, preserveInterruptedStop} {
		dir := t.TempDir()
		path := filepath.Join(dir, "worker.json")
		worker := NewResidentWorker("worker", WorkerDescriptor{PID: pid}, path)
		s := &Supervisor{log: NewRotatingLog(filepath.Join(dir, "daemon.log"))}
		if err := s.persistStopTombstoneStop(t.Context(), worker, true); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if s.retireWorkerAfterStop(t.Context(), worker, policy) {
			t.Fatal("graceful retirement removed an unfinished archive stop")
		}
		after, err := os.ReadFile(path)
		if err != nil || string(after) != string(before) {
			t.Fatalf("archive tombstone changed or disappeared: %v", err)
		}
		if !s.retireWorkerAfterStop(t.Context(), worker, archiveCleanupComplete) {
			t.Fatal("completed archive cleanup should permit retirement")
		}
		if err := s.persistStopTombstoneStop(t.Context(), worker, false); err == nil {
			t.Fatal("late stop accepted after descriptor retirement")
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("retired descriptor still exists or was recreated: %v", err)
		}
	}
}

func TestRetireWorkerReadsInterruptedWorkWithoutTakingWriterLock(t *testing.T) {
	pid := uint32(os.Getpid())
	current := GetProcessStartID(pid)
	if current == nil {
		t.Skip("process start identity is unavailable")
	}
	old := "retired:" + *current
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "recovery.jsonl")
	journal, err := OpenWorkerRecoveryJournal(dir, journalPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	if err := journal.Record("active", "session", nil, true, "prompt"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "worker.json")
	stopAt, archive := "2026-12-04T00:00:00Z", false
	worker := NewResidentWorker("worker", WorkerDescriptor{
		PID: uint64(pid), ProcessStartID: &old, RecoveryJournalPath: journalPath,
		StopRequestedAt: &stopAt, ArchiveOnStop: &archive,
	}, path)
	if err := PersistWorker(path, worker.DescriptorSnapshot()); err != nil {
		t.Fatal(err)
	}
	supervisor := &Supervisor{options: SupervisorOptions{AgentDir: dir}, log: NewRotatingLog(filepath.Join(dir, "daemon.log"))}
	if supervisor.retireWorkerAfterStop(t.Context(), worker, preserveInterruptedStop) {
		t.Fatal("retired a worker with interrupted work while the journal was locked")
	}
	if !ReadInterrupted(dir, journalPath) {
		t.Fatal("interrupted work was not preserved")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var persisted WorkerDescriptor
	if err := json.Unmarshal(data, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.StopRequestedAt != nil || persisted.ArchiveOnStop != nil {
		t.Fatalf("stop tombstone was not cleared for adoption: %+v", persisted)
	}
}

func TestRetireWorkerPreservesPendingIdentityUntilDescriptorIsRemoved(t *testing.T) {
	pid := uint32(os.Getpid())
	current := GetProcessStartID(pid)
	if current == nil {
		t.Skip("process start identity is unavailable")
	}
	// A mismatched start identity proves this descriptor does not own our PID.
	old := "retired:" + *current
	path := filepath.Join(t.TempDir(), "worker.json")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	obstruction := filepath.Join(path, "nonempty")
	if err := os.WriteFile(obstruction, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteIdentityPending(path, "moved", "moved.jsonl", "now"); err != nil {
		t.Fatal(err)
	}
	worker := NewResidentWorker("worker", WorkerDescriptor{PID: uint64(pid), ProcessStartID: &old}, path)
	supervisor := &Supervisor{log: NewRotatingLog(filepath.Join(filepath.Dir(path), "daemon.log"))}
	if supervisor.retireWorkerAfterStop(t.Context(), worker, retireGracefulStop) {
		t.Fatal("retirement succeeded without removing the descriptor")
	}
	if id, file, movedAt, ok := ReadIdentityPending(path); !ok || id != "moved" || file != "moved.jsonl" || movedAt != "now" {
		t.Fatalf("pending identity lost after failed retirement: %q %q %q %v", id, file, movedAt, ok)
	}
	if err := os.Remove(obstruction); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !supervisor.retireWorkerAfterStop(t.Context(), worker, retireGracefulStop) {
		t.Fatal("retirement retry failed")
	}
	if _, err := os.Stat(identityPendingPath(path)); !os.IsNotExist(err) {
		t.Fatalf("retirement retry did not clear pending identity: %v", err)
	}
}

func TestOverlappingStopsPreserveArchiveIntent(t *testing.T) {
	for range 40 {
		path := filepath.Join(t.TempDir(), "worker.json")
		worker := NewResidentWorker("worker", WorkerDescriptor{}, path)
		s := &Supervisor{}
		start := make(chan struct{})
		results := make(chan error, 2)
		for _, archive := range []bool{true, false} {
			go func() {
				<-start
				results <- s.persistStopTombstoneStop(t.Context(), worker, archive)
			}()
		}
		close(start)
		for range 2 {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var persisted WorkerDescriptor
		if err := json.Unmarshal(data, &persisted); err != nil {
			t.Fatal(err)
		}
		if persisted.StopRequestedAt == nil || persisted.ArchiveOnStop == nil || !*persisted.ArchiveOnStop {
			t.Fatal("overlapping stop requests lost durable archive intent")
		}
	}
}

func TestPersistStopTombstoneStopPersistsArchiveVariant(t *testing.T) {
	for _, archive := range []bool{false, true} {
		t.Run(fmt.Sprintf("archive_%v", archive), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "worker.json")
			resident := &ResidentWorker{WorkerID: "worker", DescriptorPath: path, Descriptor: WorkerDescriptor{Version: 2, WorkerID: "worker", PID: 123, SocketPath: "/tmp/worker.sock", RecoveryJournalPath: "/tmp/recovery.jsonl", SupervisorSocketPath: "/tmp/daemon.sock", AuthenticationToken: "token", CreatedAt: "created", UpdatedAt: "updated", Lifecycle: "ready", CreateCommand: WorkerCreateCommand{Rest: map[string]json.RawMessage{}}}}
			supervisor := &Supervisor{}
			if err := supervisor.persistStopTombstoneStop(context.Background(), resident, archive); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var persisted WorkerDescriptor
			if err := json.Unmarshal(data, &persisted); err != nil {
				t.Fatal(err)
			}
			if persisted.StopRequestedAt == nil || persisted.ArchiveOnStop == nil || *persisted.ArchiveOnStop != archive {
				t.Fatalf("persisted stop intent %+v", persisted)
			}
		})
	}
}

func TestRecoveryJournalOwnerDeathRequiresEvidence(t *testing.T) {
	dead, alive := false, true
	old, current, same := "old", "current", "old"
	cases := []struct {
		name               string
		alive              *bool
		expected, observed *string
		want               bool
	}{
		{"unknown", nil, &old, &current, false},
		{"dead", &dead, &old, &old, true},
		{"alive reused pid", &alive, &old, &current, true},
		{"alive same process", &alive, &old, &same, false},
		{"alive missing identity", &alive, nil, &current, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RecoveryJournalOwnerIsGone(tc.alive, tc.expected, tc.observed); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

type stopOpsFake struct {
	calls        []string
	tombstoneErr error
	owned        bool
	routeErr     error
}

func (f *stopOpsFake) PersistStopTombstone(context.Context, *ResidentWorker) error {
	f.calls = append(f.calls, "tombstone")
	return f.tombstoneErr
}
func (f *stopOpsFake) TransitionWorker(*ResidentWorker, WorkerTransition) {
	f.calls = append(f.calls, "transition")
}
func (f *stopOpsFake) RouteWorkerCommand(context.Context, *ResidentWorker, string, uint64) error {
	f.calls = append(f.calls, "shutdown")
	return f.routeErr
}
func (f *stopOpsFake) RetireWorkerAfterStop(context.Context, *ResidentWorker, bool) bool {
	f.calls = append(f.calls, "retire")
	return false
}
func (f *stopOpsFake) WorkerIsClientOwned(*ResidentWorker) bool {
	f.calls = append(f.calls, "owned?")
	return f.owned
}
func (f *stopOpsFake) FinalizeOwnedWorkerStop(context.Context, *ResidentWorker) {
	f.calls = append(f.calls, "finalize-owned")
}
func (f *stopOpsFake) RemoveWorker(context.Context, *ResidentWorker) {
	f.calls = append(f.calls, "remove")
}
func (f *stopOpsFake) BroadcastHeartbeatsChanged() { f.calls = append(f.calls, "broadcast") }
func (f *stopOpsFake) PassivateRosterWorkerForStop(context.Context, *ResidentWorker, bool) {
	f.calls = append(f.calls, "passivate")
}
func (f *stopOpsFake) LogWorkerStop(string) { f.calls = append(f.calls, "log") }

func TestStopWorkerPersistsFirstAndSettlesAfterRouteFailure(t *testing.T) {
	f := &stopOpsFake{owned: true, routeErr: errors.New("worker disconnected")}
	if err := StopWorker(context.Background(), f, &ResidentWorker{}); err != nil {
		t.Fatal(err)
	}
	want := []string{"tombstone", "transition", "shutdown", "log", "retire", "owned?", "finalize-owned", "remove", "broadcast", "passivate"}
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %v, want %v", f.calls, want)
	}
}

func TestStopWorkerTombstoneFailureLeavesWorkerUntouched(t *testing.T) {
	f := &stopOpsFake{tombstoneErr: errors.New("disk")}
	if err := StopWorker(context.Background(), f, &ResidentWorker{}); err == nil {
		t.Fatal("expected persistence failure")
	}
	if !reflect.DeepEqual(f.calls, []string{"tombstone"}) {
		t.Fatalf("calls %v", f.calls)
	}
}

type tombstoneOpsFake struct {
	calls                         []string
	kill, settled, retired, owned bool
	processGone                   bool
}

func (f *tombstoneOpsFake) ArchiveOnStop(context.Context, *ResidentWorker) bool {
	f.calls = append(f.calls, "archive?")
	return f.kill
}
func (f *tombstoneOpsFake) TransitionWorker(*ResidentWorker, WorkerTransition) {
	f.calls = append(f.calls, "transition")
}
func (f *tombstoneOpsFake) ConnectWorkerForStop(context.Context, *ResidentWorker, time.Time) error {
	f.calls = append(f.calls, "connect")
	return nil
}
func (f *tombstoneOpsFake) RouteWorkerCommand(_ context.Context, _ *ResidentWorker, command string, _ time.Duration) error {
	f.calls = append(f.calls, command)
	return nil
}
func (f *tombstoneOpsFake) StopProcessBeforeArchive(context.Context, *ResidentWorker) bool {
	f.calls = append(f.calls, "stop-process")
	return f.processGone
}

func TestTombstonedArchiveKeepsDescriptorWhenWorkerMayBeAlive(t *testing.T) {
	ops := &tombstoneOpsFake{kill: true, settled: true, retired: true}
	FinishTombstonedStop(t.Context(), ops, &ResidentWorker{}, true)
	want := []string{"archive?", "transition", "connect", "kill", "stop-process", "log"}
	if !reflect.DeepEqual(ops.calls, want) {
		t.Fatalf("calls %v, want %v", ops.calls, want)
	}
}

func (f *tombstoneOpsFake) FinalizeArchivedWorkerStop(context.Context, *ResidentWorker) bool {
	f.calls = append(f.calls, "finalize")
	return f.settled
}
func (f *tombstoneOpsFake) FinalizeOwnedWorkerStop(context.Context, *ResidentWorker) {
	f.calls = append(f.calls, "finalize-owned")
}
func (f *tombstoneOpsFake) RetireWorkerAfterStop(context.Context, *ResidentWorker, stopRetirementPolicy) bool {
	f.calls = append(f.calls, "retire")
	return f.retired
}
func (f *tombstoneOpsFake) WorkerIsClientOwned(*ResidentWorker) bool {
	f.calls = append(f.calls, "owned?")
	return f.owned
}
func (f *tombstoneOpsFake) LogWorkerStop(string) { f.calls = append(f.calls, "log") }

func TestFinishTombstonedStopUsesOriginalIntent(t *testing.T) {
	f := &tombstoneOpsFake{kill: true, processGone: true, settled: true, retired: true}
	FinishTombstonedStop(context.Background(), f, &ResidentWorker{}, true)
	want := []string{"archive?", "transition", "connect", "kill", "stop-process", "finalize", "retire", "log"}
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %v want %v", f.calls, want)
	}
	resumable := &tombstoneOpsFake{owned: true, retired: true}
	FinishTombstonedStop(context.Background(), resumable, &ResidentWorker{}, false)
	want = []string{"archive?", "owned?", "finalize-owned", "retire", "log"}
	if !reflect.DeepEqual(resumable.calls, want) {
		t.Fatalf("calls %v want %v", resumable.calls, want)
	}
}

type idleOpsFake struct {
	owned             bool
	threshold         uint64
	enabled, acquired bool
	calls             []string
}

func (o *idleOpsFake) FindWorkerByToken(context.Context, string) (*ResidentWorker, bool) {
	o.calls = append(o.calls, "auth")
	return &ResidentWorker{}, true
}
func (o *idleOpsFake) WorkerIsClientOwned(*ResidentWorker) bool {
	o.calls = append(o.calls, "owner?")
	return o.owned
}
func (o *idleOpsFake) IdleEvictionMinutes(context.Context) (uint64, bool, error) {
	o.calls = append(o.calls, "setting")
	return o.threshold, o.enabled, nil
}
func (o *idleOpsFake) TryAcquireWorkerEvictionFence(*ResidentWorker) (func(), bool) {
	o.calls = append(o.calls, "fence")
	return func() { o.calls = append(o.calls, "release") }, o.acquired
}
func (o *idleOpsFake) StopWorkerWithEvictionFence(_ context.Context, _ *ResidentWorker, release func()) error {
	o.calls = append(o.calls, "stop")
	release()
	return nil
}
func (o *idleOpsFake) LogWorkerStop(string) { o.calls = append(o.calls, "log") }
func TestIdlePassivationRechecksThresholdAndDefersWithoutFence(t *testing.T) {
	reported := uint64(5)
	ops := &idleOpsFake{threshold: 10, enabled: true, acquired: true}
	ok, err := HandleWorkerIdlePassivation(context.Background(), ops, "token", &reported)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	want := []string{"auth", "owner?", "setting"}
	if !reflect.DeepEqual(ops.calls, want) {
		t.Fatalf("stale claim calls %v", ops.calls)
	}
	ops = &idleOpsFake{threshold: 10, enabled: true, acquired: false}
	ok, err = HandleWorkerIdlePassivation(context.Background(), ops, "token", nil)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	want = []string{"auth", "owner?", "setting", "fence"}
	if !reflect.DeepEqual(ops.calls, want) {
		t.Fatalf("unfenced passivation calls %v", ops.calls)
	}
}

type childTombstoneOpsFake struct {
	sessionFile, sessionDir, descriptorID string
	calls                                 []string
	ledgerErr                             error
}

func (o *childTombstoneOpsFake) RLMChildIdentity(*ResidentWorker) (string, string, string, error) {
	return o.sessionFile, o.sessionDir, o.descriptorID, nil
}
func (o *childTombstoneOpsFake) AppendRLMChildDeletion(_ context.Context, id, file, reason string) error {
	o.calls = append(o.calls, "ledger:"+id+":"+file+":"+reason)
	return o.ledgerErr
}
func (o *childTombstoneOpsFake) LogWorkerStop(line string) { o.calls = append(o.calls, "log:"+line) }
func TestTombstoneRLMChildWritesLedgerBeforeDisplayTombstone(t *testing.T) {
	dir := t.TempDir()
	sessionFile := filepath.Join(dir, "session.jsonl")
	parent := "parent"
	prompt := "spawn"
	display := RLMSubagentDisplayEntry{Type: "rlm_subagent", ChildID: "child", SessionName: "worker", SessionDir: dir, SessionFile: sessionFile, RLMParentNodeID: &parent, Prompt: &prompt, Status: "running", CreatedAt: 7}
	if _, err := WriteRLMSubagentDisplay(display); err != nil {
		t.Fatal(err)
	}
	ops := &childTombstoneOpsFake{sessionFile: sessionFile, sessionDir: dir, descriptorID: "child"}
	if err := TombstoneRLMChild(context.Background(), ops, &ResidentWorker{}, "", "deleted"); err != nil {
		t.Fatal(err)
	}
	got := ReadRLMSubagentDisplay(dir)
	if got == nil || got.Status != "deleted" || got.ChildID != "child" || got.SessionName != "worker" || got.RLMParentNodeID == nil || *got.RLMParentNodeID != "parent" || got.CreatedAt != 7 {
		t.Fatalf("tombstone %+v", got)
	}
	if !reflect.DeepEqual(ops.calls, []string{"ledger:child:" + sessionFile + ":deleted"}) {
		t.Fatalf("calls %v", ops.calls)
	}
}

// A daemon restart used to delete the descriptor of an idle session with an active goal, so boot
// could never revive it and the goal stopped until a user opened the session.
func TestShutdownKeepsIdleActiveGoalWorker(t *testing.T) {
	const pid = 1 << 30
	if alive, err := IsProcessAlive(pid); alive || err != nil {
		t.Skipf("fixture PID is not known to be dead: alive=%t, error=%v", alive, err)
	}
	dir := t.TempDir()
	sessionFile := filepath.Join(dir, "session.jsonl")
	rows := `{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/tmp"}
{"type":"custom","id":"g1","timestamp":"2026-01-01T00:00:01.000Z","customType":"thread_goal_state","data":{"active":true,"status":"active","goalId":"id","objective":"objective","tokensUsed":0,"timeUsedSeconds":0,"continuationsUsed":0}}
`
	if err := os.WriteFile(sessionFile, []byte(rows), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "worker.json")
	worker := NewResidentWorker("worker", WorkerDescriptor{PID: pid, SessionFile: sessionFile}, path)
	if err := PersistWorker(path, worker.DescriptorSnapshot()); err != nil {
		t.Fatal(err)
	}
	s := &Supervisor{log: NewRotatingLog(filepath.Join(dir, "daemon.log"))}
	if s.retireWorkerAfterStop(t.Context(), worker, preserveInterruptedStop) {
		t.Fatal("shutdown retired an idle worker with an active goal")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("descriptor removed: %v", err)
	}
}
