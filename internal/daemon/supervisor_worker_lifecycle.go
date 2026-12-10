package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	core "github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
	"github.com/google/uuid"
)

// RecoveryJournalOwnerIsGone applies the journal-owner proof used before retiring
// a recovery journal. Unknown liveness is never treated as proof of death.
func RecoveryJournalOwnerIsGone(processAlive *bool, expectedStartID, currentStartID *string) bool {
	if processAlive == nil {
		return false
	}
	if !*processAlive {
		return true
	}
	return expectedStartID != nil && currentStartID != nil && *expectedStartID != *currentStartID
}

// WorkerProcessGone requires positive process-liveness evidence before treating a worker as stopped.
func WorkerProcessGone(ctx context.Context, pid uint64, expectedStartID *string) bool {
	if ctx.Err() != nil || pid == 0 || pid > uint64(^uint32(0)) {
		return false
	}
	alive, err := IsProcessAlive(uint32(pid))
	if err != nil {
		return false
	}
	return WorkerProcessIdentityGone(pid, &alive, expectedStartID, GetProcessStartID(uint32(pid)))
}

// WorkerProcessIdentityGone reports whether a known PID is dead or has been
// reused by a different process. PID zero and out-of-range identities prove nothing.
func WorkerProcessIdentityGone(pid uint64, processAlive *bool, expectedStartID, currentStartID *string) bool {
	if pid == 0 || pid > uint64(^uint32(0)) {
		return false
	}
	return RecoveryJournalOwnerIsGone(processAlive, expectedStartID, currentStartID)
}

// WorkerStopOperations is the supervisor-owned side-effect boundary for stopping a
// resident worker. PersistStopTombstone must durably record intent before any route
// or process action; RetireWorkerAfterStop may remove the descriptor only after
// proving the process is gone.
type WorkerStopOperations interface {
	PersistStopTombstone(context.Context, *ResidentWorker) error
	TransitionWorker(*ResidentWorker, WorkerTransition)
	RouteWorkerCommand(context.Context, *ResidentWorker, string, uint64) error
	RetireWorkerAfterStop(context.Context, *ResidentWorker, bool) bool
	WorkerIsClientOwned(*ResidentWorker) bool
	FinalizeOwnedWorkerStop(context.Context, *ResidentWorker)
	RemoveWorker(context.Context, *ResidentWorker)
	BroadcastHeartbeatsChanged()
	PassivateRosterWorkerForStop(context.Context, *ResidentWorker, bool)
	LogWorkerStop(string)
}

// StopWorker preserves the durable stop ordering: write tombstone first, then
// stop routing, request graceful shutdown, retire only when safe, and settle
// registry/roster state even when the worker does not answer shutdown.
func StopWorker(ctx context.Context, ops WorkerStopOperations, resident *ResidentWorker) error {
	if err := ops.PersistStopTombstone(ctx, resident); err != nil {
		return err
	}
	ops.TransitionWorker(resident, RetireStopped)
	if err := ops.RouteWorkerCommand(ctx, resident, "shutdown", RouteTimeout()); err != nil {
		ops.LogWorkerStop("shutdown request failed: " + err.Error())
	}
	ops.RetireWorkerAfterStop(ctx, resident, false)
	ephemeral := ops.WorkerIsClientOwned(resident)
	if ephemeral {
		ops.FinalizeOwnedWorkerStop(ctx, resident)
	}
	ops.RemoveWorker(ctx, resident)
	ops.BroadcastHeartbeatsChanged()
	ops.PassivateRosterWorkerForStop(ctx, resident, ephemeral)
	return nil
}

// FinishPlainKillStop completes the durable half of a kill command regardless
// of its forwarding result. Unlike a resumable stop, the archived tombstone and
// scheduled-job cleanup are owned by the implementation hook.
type PlainKillStopOperations interface {
	StopWorker(context.Context, *ResidentWorker) error
	FinalizeArchivedWorkerStop(context.Context, *ResidentWorker, map[string]any)
	LogWorkerStop(string)
}

func FinishPlainKillStop(ctx context.Context, ops PlainKillStopOperations, resident *ResidentWorker, rest map[string]any) {
	if err := ops.StopWorker(ctx, resident); err != nil {
		ops.LogWorkerStop("stop after kill failed; stop remains retryable: " + err.Error())
		return
	}
	ops.FinalizeArchivedWorkerStop(ctx, resident, rest)
}

// TombstonedStopOperations provides the recovery/adoption stop legs. The archive
// flag distinguishes irreversible kill from resumable per-session shutdown.
type TombstonedStopOperations interface {
	ArchiveOnStop(context.Context, *ResidentWorker) bool
	TransitionWorker(*ResidentWorker, WorkerTransition)
	ConnectWorkerForStop(context.Context, *ResidentWorker, time.Time) error
	RouteWorkerCommand(context.Context, *ResidentWorker, string, time.Duration) error
	StopProcessBeforeArchive(context.Context, *ResidentWorker) bool
	FinalizeArchivedWorkerStop(context.Context, *ResidentWorker) bool
	FinalizeOwnedWorkerStop(context.Context, *ResidentWorker)
	RetireWorkerAfterStop(context.Context, *ResidentWorker, stopRetirementPolicy) bool
	WorkerIsClientOwned(*ResidentWorker) bool
	LogWorkerStop(string)
}

// FinishTombstonedStop completes a stop interrupted by a supervisor restart.
// It retries the original command when the process is alive and retains the
// descriptor whenever finalization or process retirement is not proven.
func FinishTombstonedStop(ctx context.Context, ops TombstonedStopOperations, resident *ResidentWorker, alive bool) {
	kill := ops.ArchiveOnStop(ctx, resident)
	if alive {
		ops.TransitionWorker(resident, RequestStop)
		command := "shutdown"
		if kill {
			command = "kill"
		}
		deadline := time.Now().Add(time.Second)
		if ops.ConnectWorkerForStop(ctx, resident, deadline) == nil {
			if remaining := time.Until(deadline); remaining > 0 {
				_ = ops.RouteWorkerCommand(ctx, resident, command, remaining)
			}
		}
	}
	if kill {
		if ops.StopProcessBeforeArchive(ctx, resident) && ops.FinalizeArchivedWorkerStop(ctx, resident) && ops.RetireWorkerAfterStop(ctx, resident, archiveCleanupComplete) {
			ops.LogWorkerStop("finished tombstoned kill stop")
		} else {
			ops.LogWorkerStop("tombstoned kill stop unsettled; descriptor retained")
		}
		return
	}
	if ops.WorkerIsClientOwned(resident) {
		ops.FinalizeOwnedWorkerStop(ctx, resident)
	}
	if ops.RetireWorkerAfterStop(ctx, resident, retireGracefulStop) {
		ops.LogWorkerStop("finished tombstoned per-session stop")
	}
}

// WorkerIdlePassivationOperations owns the settings read, permit fence and
// existing graceful-stop implementation used by worker-requested passivation.
type WorkerIdlePassivationOperations interface {
	FindWorkerByToken(context.Context, string) (*ResidentWorker, bool)
	WorkerIsClientOwned(*ResidentWorker) bool
	IdleEvictionMinutes(context.Context) (uint64, bool, error)
	TryAcquireWorkerEvictionFence(*ResidentWorker) (func(), bool)
	StopWorkerWithEvictionFence(context.Context, *ResidentWorker, func()) error
	LogWorkerStop(string)
}

// HandleWorkerIdlePassivation re-reads the setting after authentication, checks
// the reported threshold, and defers the stop when an in-flight route holds a permit.
func HandleWorkerIdlePassivation(ctx context.Context, ops WorkerIdlePassivationOperations, token string, reported *uint64) (bool, error) {
	resident, ok := ops.FindWorkerByToken(ctx, token)
	if !ok || resident == nil {
		return false, fmt.Errorf("Worker authentication failed")
	}
	if ops.WorkerIsClientOwned(resident) {
		return false, fmt.Errorf("Idle passivation is refused for a client-owned worker")
	}
	threshold, enabled, err := ops.IdleEvictionMinutes(ctx)
	if err != nil {
		return false, err
	}
	if !enabled {
		return true, nil
	}
	if reported != nil && *reported != threshold {
		return true, nil
	}
	release, acquired := ops.TryAcquireWorkerEvictionFence(resident)
	if !acquired {
		return true, nil
	}
	if err := ops.StopWorkerWithEvictionFence(ctx, resident, release); err != nil {
		return false, fmt.Errorf("idle passivation stop failed: %w", err)
	}
	ops.LogWorkerStop(fmt.Sprintf("worker passivated idle (idleEvictionMinutes=%d)", threshold))
	return true, nil
}

// RLMChildTombstoneOperations connects a supervisor resident to the durable spawn
// ledger. Ledger deletion is authoritative; display-file reconciliation is best effort.
type RLMChildTombstoneOperations interface {
	RLMChildIdentity(*ResidentWorker) (sessionFile, sessionDir, childID string, err error)
	AppendRLMChildDeletion(context.Context, string, string, string) error
	LogWorkerStop(string)
}

// TombstoneRLMChild records topology deletion before writing the display tombstone.
// Existing prompt/model metadata is retained when it can be read from the child dir.
func TombstoneRLMChild(ctx context.Context, ops RLMChildTombstoneOperations, resident *ResidentWorker, agentDir, childID, reason string) error {
	sessionFile, sessionDir, descriptorChildID, err := ops.RLMChildIdentity(resident)
	if err != nil {
		return err
	}
	if sessionFile == "" {
		return fmt.Errorf("deleted RLM subagent has no session file")
	}
	if sessionDir == "" {
		sessionDir = filepath.Dir(sessionFile)
	}
	if childID == "" {
		childID = descriptorChildID
	}
	if childID == "" {
		return fmt.Errorf("deleted RLM subagent is missing its child id")
	}
	if err := ops.AppendRLMChildDeletion(ctx, childID, sessionFile, reason); err != nil {
		return fmt.Errorf("tombstone RLM subagent %s: %w", childID, err)
	}
	entry := ReadRLMSubagentDisplay(agentDir, sessionDir)
	tombstone := RLMSubagentDisplayEntry{Type: "rlm_subagent", ChildID: childID, SessionDir: sessionDir, SessionFile: sessionFile, Status: "deleted"}
	if entry != nil {
		tombstone.SessionName = entry.SessionName
		tombstone.SessionFile = entry.SessionFile
		tombstone.RLMParentNodeID = entry.RLMParentNodeID
		tombstone.Prompt = entry.Prompt
		tombstone.SpawnCode = entry.SpawnCode
		tombstone.Model = entry.Model
		tombstone.CreatedAt = entry.CreatedAt
	}
	if _, err := WriteRLMSubagentDisplay(agentDir, tombstone); err != nil {
		ops.LogWorkerStop(fmt.Sprintf("failed to reconcile display entry for tombstoned RLM subagent %s: %v", childID, err))
	}
	return nil
}

type workerSocketWriter struct{ conn net.Conn }

func (w workerSocketWriter) WriteFrame(ctx context.Context, header, payload []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = w.conn.SetWriteDeadline(time.Now()) })
	if deadline, ok := ctx.Deadline(); ok {
		_ = w.conn.SetWriteDeadline(deadline)
	}
	err := types.WriteFrame(w.conn, header, payload, types.DefaultPrivateFrameLimits)
	stop()
	_ = w.conn.SetWriteDeadline(time.Time{})
	return err
}

type workerSocketReader struct {
	conn   net.Conn
	reader *types.PrivateFrameReader
}

func (r workerSocketReader) ReadFrame(ctx context.Context) ([]byte, []byte, error) {
	stop := context.AfterFunc(ctx, func() { _ = r.conn.SetReadDeadline(time.Now()) })
	frame, ok, err := r.reader.ReadFrame()
	stop()
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, net.ErrClosed
	}
	return frame.Header, frame.Payload, nil
}

func (s *Supervisor) WorkerConnectSpec(_ context.Context, resident *ResidentWorker) (WorkerConnectSpec, error) {
	d := resident.DescriptorSnapshot()
	if d.SocketPath == "" || d.AuthenticationToken == "" {
		return WorkerConnectSpec{}, fmt.Errorf("worker descriptor is missing socket or authentication token")
	}
	return WorkerConnectSpec{SocketPath: d.SocketPath, Token: d.AuthenticationToken, SupervisorGeneration: WorkerSupervisorPID(os.Getpid()), SupervisorSocketPath: s.options.SocketPath}, nil
}
func (s *Supervisor) BeginWorkerConnection(resident *ResidentWorker) uint64 {
	return resident.BeginConnection()
}
func (s *Supervisor) ConnectWorker(ctx context.Context, resident *ResidentWorker, deadline time.Time) error {
	return ConnectWorker(ctx, s, resident, deadline, true)
}
func (s *Supervisor) ConnectWorkerForStop(ctx context.Context, resident *ResidentWorker, deadline time.Time) error {
	return ConnectWorker(ctx, s, resident, deadline, false)
}
func (s *Supervisor) InstallAuthenticatedWorkerConnection(ctx context.Context, resident *ResidentWorker, epoch uint64, conn net.Conn, reader *types.PrivateFrameReader, peerCapable bool) error {
	// The connection outlives the request that opened it (create, wake, attach);
	// it ends through connectionCancel or the socket closing.
	pumpCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	if !resident.InstallCommandChannel(epoch, WorkerInflightCapacity) {
		cancel()
		return fmt.Errorf("worker connection superseded")
	}
	resident.mu.Lock()
	if epoch != resident.connectionEpoch {
		resident.mu.Unlock()
		cancel()
		return fmt.Errorf("worker connection superseded")
	}
	oldCancel, oldConn := resident.connectionCancel, resident.connection
	resident.connectionCancel, resident.connection = cancel, conn
	resident.peerTransportCapable = peerCapable
	resident.mu.Unlock()
	if oldCancel != nil {
		oldCancel()
	}
	if oldConn != nil {
		_ = oldConn.Close()
	}
	resident.Transition(ConnectionInstalled)
	requests := make(chan WorkerRequest, WorkerInflightCapacity)
	go func() {
		defer close(requests)
		for {
			req, err := resident.ReceiveCommand(pumpCtx, epoch)
			if err != nil {
				return
			}
			select {
			case requests <- req:
			case <-pumpCtx.Done():
				return
			}
		}
	}()
	go RunWorkerWriterPump(pumpCtx, workerSocketWriter{conn}, requests, resident, epoch, s)
	go RunWorkerReaderPump(pumpCtx, workerSocketReader{conn, reader}, resident, epoch, s)
	return nil
}
func (s *Supervisor) WorkerConnectionFailed(ctx context.Context, resident *ResidentWorker, epoch uint64) {
	s.NoteWorkerConnectionLost(ctx, resident, epoch)
}
func (s *Supervisor) FailUnsentWorkerRequest(_ context.Context, resident *ResidentWorker, id string) {
	message := "worker connection lost before request was sent"
	resident.ResolvePending(id, WorkerReply{Typed: &DaemonResponse{Success: false, Error: &message}})
}
func (s *Supervisor) NoteWorkerConnectionLost(_ context.Context, resident *ResidentWorker, epoch uint64) {
	resident.mu.Lock()
	if resident.connectionEpoch != epoch {
		resident.mu.Unlock()
		return
	}
	cancel, conn := resident.connectionCancel, resident.connection
	resident.connectionCancel = nil
	resident.connection = nil
	resident.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if conn != nil {
		_ = conn.Close()
	}
	resident.NoteConnectionLost(epoch)
	resident.Transition(ConnectionLost)
}
func (s *Supervisor) HandleWorkerFrame(ctx context.Context, resident *ResidentWorker, epoch uint64, header, payload []byte) {
	DispatchWorkerFrame(ctx, s, resident, epoch, header, payload)
}
func (s *Supervisor) RejectPendingWorkerRequests(_ context.Context, resident *ResidentWorker, epoch uint64) {
	if resident.ConnectionIsCurrent(epoch) {
		resident.RejectPending("worker connection lost")
	}
}
func (s *Supervisor) WorkerConnectionIsCurrent(resident *ResidentWorker, epoch uint64) bool {
	return resident.ConnectionIsCurrent(epoch)
}
func (s *Supervisor) DeclareWorkerCompactionTerminal(_ context.Context, resident *ResidentWorker) {
	s.declareCompactionTerminal(resident, resident.Compaction().ObserveWorkerGone)
}
func (s *Supervisor) ResolvePendingWorkerReply(_ context.Context, resident *ResidentWorker, id string, reply WorkerRelay) {
	resident.ResolvePending(id, WorkerReply{Relayed: &reply})
}
func (s *Supervisor) ObserveWorkerCompactionEvent(_ context.Context, resident *ResidentWorker, active, kind, reason string) error {
	switch kind {
	case "compaction_start":
		if epoch, carried := resident.Compaction().Arm(active, reason); carried {
			go s.watchUnresolvedCompactionAbort(resident, epoch)
		}
	case "compaction_end":
		journal := s.compactionJournal
		if journal == nil {
			resident.Compaction().ObserveEnd()
			return nil
		}
		journal.mu.Lock()
		resident.Compaction().ObserveEnd()
		err := journal.consumeLocked(active)
		journal.mu.Unlock()
		if err != nil {
			s.logLine(fmt.Sprintf("terminal compaction journal clear failed for %q: %v", active, err))
			return err
		}
	}
	return nil
}
func (s *Supervisor) PublishWorkerSessionEvent(_ context.Context, active string, data json.RawMessage) {
	s.subscribers.Publish(active, data)
}
func (s *Supervisor) InvalidateWorkerHeartbeats(resident *ResidentWorker) {
	resident.InvalidateHeartbeatSnapshot()
}
func (s *Supervisor) BroadcastWorkerEvent(_ context.Context, data json.RawMessage) {
	s.publishSupervisorEvent(data)
}
func (s *Supervisor) publishSupervisorEvent(data json.RawMessage) {
	select {
	case s.events <- data:
	default:
		s.logLine("supervisor event queue is full; dropped worker event")
	}
}

func (s *Supervisor) FindWorkerByToken(ctx context.Context, token string) (*ResidentWorker, bool) {
	if err := ctx.Err(); err != nil {
		return nil, false
	}
	resident := s.registry.FindByToken(token)
	return resident, resident != nil
}

func (s *Supervisor) IdleEvictionMinutes(context.Context) (uint64, bool, error) {
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "/"
	}
	settings := core.CreateSettingsManager(cwd, s.options.AgentDir).GetIdleEviction()
	if settings.Kind == core.IdleEvictionKindOff {
		return 0, false, nil
	}
	return settings.Minutes, true, nil
}

func (s *Supervisor) TryAcquireWorkerEvictionFence(resident *ResidentWorker) (func(), bool) {
	if resident == nil {
		return nil, false
	}
	acquired := 0
	for acquired < WorkerInflightCapacity {
		select {
		case resident.inflight <- struct{}{}:
			acquired++
		default:
			for range acquired {
				<-resident.inflight
			}
			return nil, false
		}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			for range acquired {
				<-resident.inflight
			}
		})
	}, true
}

func (s *Supervisor) StopWorkerWithEvictionFence(ctx context.Context, resident *ResidentWorker, release func()) error {
	defer release()
	return StopWorker(ctx, workerEvictionStopOps{stopOps: stopOps{s}, release: release}, resident)
}

type workerEvictionStopOps struct {
	stopOps
	release func()
}

func (ops workerEvictionStopOps) RouteWorkerCommand(ctx context.Context, resident *ResidentWorker, command string, timeout uint64) error {
	ops.release()
	return ops.stopOps.RouteWorkerCommand(ctx, resident, command, timeout)
}

type stopOps struct{ *Supervisor }

func (s *Supervisor) PersistStopTombstone(ctx context.Context, w *ResidentWorker) error {
	return s.persistStopTombstoneStop(ctx, w, false)
}
func (s *Supervisor) TransitionWorker(w *ResidentWorker, t WorkerTransition) { w.Transition(t) }
func (s *Supervisor) RouteWorkerCommand(ctx context.Context, w *ResidentWorker, cmd string, ms uint64) error {
	response, err := s.routeCommandTyped(ctx, w, cmd, json.RawMessage(`{}`), time.Duration(ms)*time.Millisecond, SupervisorInternal)
	if err != nil {
		return err
	}
	if !response.Success {
		return fmt.Errorf("worker refused %s", cmd)
	}
	return nil
}
func (o stopOps) PersistStopTombstone(ctx context.Context, w *ResidentWorker) error {
	return o.persistStopTombstoneStop(ctx, w, false)
}
func (o stopOps) TransitionWorker(w *ResidentWorker, t WorkerTransition) { w.Transition(t) }
func (o stopOps) RouteWorkerCommand(ctx context.Context, w *ResidentWorker, cmd string, ms uint64) error {
	r, e := o.routeCommandTyped(ctx, w, cmd, json.RawMessage(`{}`), time.Duration(ms)*time.Millisecond, SupervisorInternal)
	if e != nil {
		return e
	}
	if !r.Success {
		return fmt.Errorf("worker refused %s", cmd)
	}
	return nil
}
func (o stopOps) RetireWorkerAfterStop(ctx context.Context, w *ResidentWorker, keep bool) bool {
	return o.retireWorkerAfterStop(ctx, w, stopRetirementPolicyForShutdown(keep))
}
func (o stopOps) WorkerIsClientOwned(w *ResidentWorker) bool {
	return w.DescriptorSnapshot().OwnerClientID != nil
}
func (o stopOps) FinalizeOwnedWorkerStop(ctx context.Context, w *ResidentWorker) {
	o.finalizeOwnedWorkerStop(ctx, w)
}
func (o stopOps) RemoveWorker(ctx context.Context, w *ResidentWorker) {
	w.CancelOwnerCleanup()
	o.registry.Remove(w.WorkerID)
	o.registry.Forget(w.WorkerID)
}
func (o stopOps) BroadcastHeartbeatsChanged() {
	o.Supervisor.BroadcastHeartbeatsChanged()
}
func (o stopOps) PassivateRosterWorkerForStop(ctx context.Context, w *ResidentWorker, ephemeral bool) {
	o.Supervisor.PassivateRosterWorker(ctx, w.WorkerID, ephemeral)
}
func (s *Supervisor) RemoveWorker(_ context.Context, w *ResidentWorker) {
	w.CancelOwnerCleanup()
	s.registry.Remove(w.WorkerID)
	s.registry.Forget(w.WorkerID)
}
func (s *Supervisor) BroadcastHeartbeatsChanged() {
	s.invalidatePassiveCatalog()
	s.publishSupervisorEvent(json.RawMessage(`{"type":"heartbeats_changed"}`))
}
func (s *Supervisor) PassivateRosterWorkerForStop(ctx context.Context, w *ResidentWorker, ephemeral bool) {
	s.PassivateRosterWorker(ctx, w.WorkerID, ephemeral)
}
func (o stopOps) LogWorkerStop(message string) { o.logLine(message) }

type tombstonedOps struct{ stopOps }

func (o tombstonedOps) StopProcessBeforeArchive(ctx context.Context, w *ResidentWorker) bool {
	return o.stopProcessAfterStop(ctx, w)
}

func (o tombstonedOps) RetireWorkerAfterStop(ctx context.Context, w *ResidentWorker, policy stopRetirementPolicy) bool {
	if !o.retireWorkerAfterStop(ctx, w, policy) {
		return false
	}
	ephemeral := o.WorkerIsClientOwned(w)
	w.CancelOwnerCleanup()
	o.RemoveWorker(ctx, w)
	o.BroadcastHeartbeatsChanged()
	o.PassivateRosterWorkerForStop(ctx, w, ephemeral)
	return true
}
func (o tombstonedOps) RouteWorkerCommand(ctx context.Context, w *ResidentWorker, cmd string, d time.Duration) error {
	response, err := o.routeCommandTyped(ctx, w, cmd, json.RawMessage(`{}`), d, SupervisorInternal)
	if err != nil {
		return err
	}
	if !response.Success {
		return fmt.Errorf("worker refused %s", cmd)
	}
	return nil
}
func (s *Supervisor) finishTombstonedStop(ctx context.Context, w *ResidentWorker, alive bool) {
	FinishTombstonedStop(ctx, tombstonedOps{stopOps{s}}, w, alive)
}
func (s *Supervisor) finishPlainKillStop(ctx context.Context, w *ResidentWorker, rest map[string]json.RawMessage) {
	w.stopMu.Lock()
	defer w.stopMu.Unlock()
	if s.registry.Get(w.WorkerID) != w {
		return
	}
	s.finishPlainKillStopLocked(ctx, w, rest)
}

// FinishIntentionalWorkerExit retries an unfinished archived stop after the process exits.
func (s *Supervisor) FinishIntentionalWorkerExit(ctx context.Context, w *ResidentWorker, epoch uint64) {
	w.stopMu.Lock()
	defer w.stopMu.Unlock()
	if s.shuttingDown.Load() || s.shutdownStarted.Load() || !w.monitorGeneration.IsCurrent(epoch) || s.registry.Get(w.WorkerID) != w || !s.ArchiveOnStop(ctx, w) {
		return
	}
	s.finishPlainKillStopLocked(ctx, w, nil)
}

func (s *Supervisor) finishPlainKillStopLocked(ctx context.Context, w *ResidentWorker, rest map[string]json.RawMessage) {
	if !s.ArchiveOnStop(ctx, w) {
		s.logLine("plain kill stop has no durable archive intent; leaving worker for recovery")
		return
	}
	plainRest := make(map[string]any, len(rest))
	for key, raw := range rest {
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			value = raw
		}
		plainRest[key] = value
	}
	FinishPlainKillStop(ctx, plainKillOps{stopOps{s}}, w, plainRest)
}

type plainKillOps struct{ stopOps }

func (o plainKillOps) StopWorker(ctx context.Context, w *ResidentWorker) error {
	if !o.stopProcessAfterStop(ctx, w) {
		return fmt.Errorf("worker process is not proven gone; descriptor retained")
	}
	return nil
}
func (o plainKillOps) FinalizeArchivedWorkerStop(ctx context.Context, w *ResidentWorker, _ map[string]any) {
	if !o.finalizeArchivedWorkerStop(ctx, w) {
		o.LogWorkerStop("archived worker cleanup failed; descriptor retained")
		return
	}
	if !o.retireWorkerAfterStop(ctx, w, archiveCleanupComplete) {
		o.LogWorkerStop("worker process retirement failed after archive; descriptor retained")
		return
	}
	ephemeral := o.WorkerIsClientOwned(w)
	w.CancelOwnerCleanup()
	o.RemoveWorker(ctx, w)
	o.BroadcastHeartbeatsChanged()
	o.PassivateRosterWorkerForStop(ctx, w, ephemeral)
}
func (s *Supervisor) RouteWorkerCommandForStop(ctx context.Context, w *ResidentWorker, cmd string, d time.Duration) error {
	_, err := s.routeCommandTyped(ctx, w, cmd, json.RawMessage(`{}`), d, SupervisorInternal)
	return err
}
func (s *Supervisor) ArchiveOnStop(_ context.Context, w *ResidentWorker) bool {
	d := w.DescriptorSnapshot()
	return d.ArchiveOnStop != nil && *d.ArchiveOnStop
}
func (s *Supervisor) FinalizeArchivedWorkerStop(ctx context.Context, w *ResidentWorker) bool {
	return s.finalizeArchivedWorkerStop(ctx, w)
}
func (s *Supervisor) RetireWorkerAfterStop(ctx context.Context, w *ResidentWorker, keep bool) bool {
	return s.retireWorkerAfterStop(ctx, w, stopRetirementPolicyForShutdown(keep))
}
func (s *Supervisor) WorkerIsClientOwned(w *ResidentWorker) bool {
	return w.DescriptorSnapshot().OwnerClientID != nil
}
func (s *Supervisor) FinalizeOwnedWorkerStop(ctx context.Context, w *ResidentWorker) {
	s.finalizeOwnedWorkerStop(ctx, w)
}
func (s *Supervisor) LogWorkerStop(message string) { s.logLine(message) }
func (s *Supervisor) reapDeadWorkerOrphans(ctx context.Context, w *ResidentWorker) {
	if err := ctx.Err(); err != nil {
		return
	}
	d := w.DescriptorSnapshot()
	if d.OrphanProcessJournalPath == nil || d.PID == 0 || d.PID > uint64(^uint32(0)) {
		return
	}
	pid := uint32(d.PID)
	alive, err := IsProcessAlive(pid)
	var aliveProof *bool
	if err == nil {
		aliveProof = &alive
	}
	current := GetProcessStartID(pid)
	if !RecoveryJournalOwnerIsGone(aliveProof, d.ProcessStartID, current) {
		return
	}
	core.ReapWorkerOrphanProcesses(s.options.AgentDir, *d.OrphanProcessJournalPath, int(pid))
}

func (s *Supervisor) stopProcessAfterStop(ctx context.Context, w *ResidentWorker) bool {
	d := w.DescriptorSnapshot()
	pid := d.PID
	if pid == 0 || pid > uint64(^uint32(0)) {
		return false
	}
	alive, err := IsProcessAlive(uint32(pid))
	if err != nil {
		return false
	}
	current := GetProcessStartID(uint32(pid))
	if WorkerProcessIdentityGone(pid, &alive, d.ProcessStartID, current) {
		alive = false
	}
	if alive {
		if d.ProcessStartID == nil || current == nil {
			if !s.stopOwnedWorkerWithoutStartID(ctx, w, d) {
				return false
			}
			alive = false
		} else {
			target := ReapTarget{PID: uint32(pid), StartID: *d.ProcessStartID, WorkerSocket: d.SocketPath, Kind: ReapWorker}
			switch StopReapTarget(ctx, target, reapTermGrace, reapKillVerify) {
			case ReapAlreadyGone, ReapTerm, ReapKill:
				alive = false
			case ReapSurvived:
				return false
			default:
				return false
			}
		}
	}
	s.reapDeadWorkerOrphans(ctx, w)
	return !alive
}

type stopRetirementPolicy uint8

const (
	retireGracefulStop stopRetirementPolicy = iota
	preserveInterruptedStop
	archiveCleanupComplete
)

func stopRetirementPolicyForShutdown(keepInterrupted bool) stopRetirementPolicy {
	if keepInterrupted {
		return preserveInterruptedStop
	}
	return retireGracefulStop
}

type ownedWorkerProcess struct {
	child      *SpawnedWorker
	descriptor WorkerDescriptor
}

func sameWorkerGeneration(a, b WorkerDescriptor) bool {
	equal := func(a, b *string) bool {
		return a == nil && b == nil || a != nil && b != nil && *a == *b
	}
	return a.PID == b.PID && equal(a.ProcessStartID, b.ProcessStartID) && equal(a.WorkerInstanceID, b.WorkerInstanceID)
}

func (s *Supervisor) retireWorkerAfterStop(ctx context.Context, w *ResidentWorker, policy stopRetirementPolicy) bool {
	return s.retireWorkerAfterStopWithProof(ctx, w, policy, s.stopProcessAfterStop)
}

func (s *Supervisor) retireWorkerAfterStopWithProof(ctx context.Context, w *ResidentWorker, policy stopRetirementPolicy, proveGone func(context.Context, *ResidentWorker) bool) bool {
	descriptor := w.DescriptorSnapshot()
	if !proveGone(ctx, w) {
		return false
	}
	w.mu.Lock()
	if !sameWorkerGeneration(descriptor, w.Descriptor) {
		w.mu.Unlock()
		return false
	}
	owned := w.ownedProcess
	w.mu.Unlock()
	if owned != nil {
		if !sameWorkerGeneration(descriptor, owned.descriptor) || descriptor.PID == 0 || descriptor.PID > uint64(^uint32(0)) || uint64(owned.child.ID()) != descriptor.PID {
			return false
		}
		waiter, ok := owned.child.Child.(interface {
			Done() <-chan struct{}
			Wait() error
		})
		if !ok {
			return false
		}
		timer := time.NewTimer(reapKillVerify)
		defer timer.Stop()
		select {
		case <-waiter.Done():
			err := waiter.Wait()
			var exitErr *exec.ExitError
			if err != nil && !errors.As(err, &exitErr) {
				return false
			}
		case <-ctx.Done():
			return false
		case <-timer.C:
			return false
		}
	}
	w.mu.Lock()
	if !sameWorkerGeneration(descriptor, w.Descriptor) || owned != w.ownedProcess {
		w.mu.Unlock()
		return false
	}
	d := w.Descriptor
	if d.ArchiveOnStop != nil && *d.ArchiveOnStop && policy != archiveCleanupComplete {
		w.mu.Unlock()
		return false
	}
	noSession := d.CreateCommand.NoSession != nil && *d.CreateCommand.NoSession
	if policy == preserveInterruptedStop && !noSession {
		d.StopRequestedAt, d.ArchiveOnStop = nil, nil
		err := PersistWorker(w.DescriptorPath, d)
		if err == nil {
			w.Descriptor = d
		}
		w.mu.Unlock()
		if err != nil {
			s.logLine(fmt.Sprintf("failed to clear worker stop intent for interrupted work: %v", err))
		}
		return false
	}
	if d.RecoveryJournalPath != "" && d.PID <= uint64(^uint32(0)) {
		pid := uint32(d.PID)
		alive, err := IsProcessAlive(pid)
		current := GetProcessStartID(pid)
		if err == nil && RecoveryJournalOwnerIsGone(&alive, d.ProcessStartID, current) {
			if err := DeleteWorkerRecoveryJournal(s.options.AgentDir, d.RecoveryJournalPath); err != nil {
				s.logLine(fmt.Sprintf("failed to delete the recovery journal of session worker %s: %v", w.WorkerID, err))
			}
		}
	}
	if err := workerdescriptors.Delete(w.DescriptorPath); err != nil && !os.IsNotExist(err) {
		w.mu.Unlock()
		s.logLine(fmt.Sprintf("failed to retire the descriptor of session worker %s: %v; descriptor kept", w.WorkerID, err))
		return false
	}
	sidecarErr := ClearIdentityPending(w.DescriptorPath)
	w.stopDescriptorRetired = true
	w.mu.Unlock()
	if sidecarErr != nil {
		s.logLine(fmt.Sprintf("failed to clear worker identity pending record: %v", sidecarErr))
	}
	w.Transition(RetireStopped)
	return true
}

func valueOrEmpty(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
func (w *SpawnedWorker) Wait() error {
	if child, ok := w.Child.(interface{ Wait() error }); ok {
		return child.Wait()
	}
	return fmt.Errorf("worker process does not support waiting")
}

func (s *Supervisor) connectWorker(ctx context.Context, w *ResidentWorker, deadline time.Time) error {
	return s.ConnectWorker(ctx, w, deadline)
}

// IsShuttingDown reports whether supervisor teardown has started.
func (s *Supervisor) IsShuttingDown() bool {
	return s.shuttingDown.Load()
}
func (s *Supervisor) WorkerSpawnSnapshot(ctx context.Context, w *ResidentWorker) (WorkerSpawnSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return WorkerSpawnSnapshot{}, err
	}
	d := w.DescriptorSnapshot()
	cwd := "/"
	if raw := d.CreateCommand.Rest["cwd"]; len(raw) > 0 {
		_ = json.Unmarshal(raw, &cwd)
	}
	clientEnv := w.LaunchEnvironment()
	if len(clientEnv) == 0 && len(d.CreateCommand.Rest["env"]) > 0 {
		_ = json.Unmarshal(d.CreateCommand.Rest["env"], &clientEnv)
	}
	orphanPath := orphanJournalPath(s.descriptorDir, w.WorkerID+"-"+uuid.NewString())
	d.OrphanProcessJournalPath = &orphanPath
	instanceID := uuid.NewString()
	d.WorkerInstanceID = &instanceID
	return WorkerSpawnSnapshot{Descriptor: workerProcessDescriptor(d), DescriptorPath: w.DescriptorPath, WorkerSocketPath: d.SocketPath, OrphanProcessJournalPath: orphanPath, WorkingDirectory: cwd, AgentDirectory: s.options.AgentDir, InternalEnvironment: WorkerLaunchEnv(s.options.AgentDir, s.options.SocketPath, instanceID, d), ClientEnvironment: clientEnv, Arguments: []string{"worker"}}, nil
}
func (s *Supervisor) PublishSpawnedWorkerDescriptor(ctx context.Context, w *ResidentWorker, d WorkerProcessDescriptor, durability WorkerSpawnDurability, child *SpawnedWorker) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if w.Descriptor.StopRequestedAt != nil || w.route.StopRequested() || w.route.Retired() {
		return fmt.Errorf("session worker %s is stopping or retired", w.WorkerID)
	}
	next := w.Descriptor
	next.PID, next.ProcessStartID, next.OrphanProcessJournalPath, next.WorkerInstanceID, next.Lifecycle = d.PID, d.ProcessStartID, d.OrphanProcessJournalPath, d.WorkerInstanceID, d.Lifecycle
	if err := PersistWorkerProcessDescriptor(w.DescriptorPath, workerProcessDescriptor(next), durability); err != nil {
		return err
	}
	if next.WorkerInstanceID != nil && (w.Descriptor.WorkerInstanceID == nil || *next.WorkerInstanceID != *w.Descriptor.WorkerInstanceID) {
		s.noteWorkerGeneration(w, next.WorkerInstanceID)
	}
	w.Descriptor = next
	if child == nil {
		w.ownedProcess = nil
	} else {
		w.ownedProcess = &ownedWorkerProcess{child: child, descriptor: cloneWorkerDescriptor(next)}
	}
	w.spawnedAtMillis = uint64(time.Now().UnixMilli())
	return nil
}
func pendingCompactionDisclosure(journal *TerminalCompactionJournal, activeSessionID string, payload map[string]any) string {
	if journal == nil {
		return ""
	}
	record, ok := journal.Pending(activeSessionID)
	if !ok {
		return ""
	}
	payload["interruptedCompaction"] = map[string]any{
		"reason": record.Reason, "sessionFile": record.SessionFile, "declaredAt": record.DeclaredAt,
	}
	return activeSessionID
}

func consumePersistedCompactionDisclosure(journal *TerminalCompactionJournal, activeSessionID string, persisted bool, log func(string)) {
	if activeSessionID == "" {
		return
	}
	if !persisted {
		log(fmt.Sprintf("terminal compaction disclosure did not persist for %s; the record stays pending for the next replacement", activeSessionID))
		return
	}
	if err := journal.Consume(activeSessionID); err != nil {
		log(fmt.Sprintf("terminal compaction journal consume failed for %s: %v", activeSessionID, err))
	}
}

func (s *Supervisor) relaunchWorker(ctx context.Context, w *ResidentWorker) (WorkerProcess, error) {
	if !s.launchDrain.admit() {
		return nil, fmt.Errorf("worker relaunch interrupted by stop")
	}
	defer s.launchDrain.done()
	state := w.RouteState()
	if state.StopRequested() || state.Retired() || w.DescriptorSnapshot().StopRequestedAt != nil || s.shuttingDown.Load() {
		return nil, fmt.Errorf("worker relaunch interrupted by stop")
	}
	w.Transition(SessionReplaying)
	// The old worker is gone for good. Declare any unresolved aborted compaction
	// before building the replacement create payload so the replay can disclose it.
	s.DeclareWorkerCompactionTerminal(ctx, w)
	deadline := time.Now().Add(time.Duration(WorkerConnectTimeout()) * time.Millisecond)
	child, err := SpawnWorkerProcess(ctx, s, w, deadline, WorkerSpawnSynced)
	if err != nil {
		return nil, err
	}
	fail := func(cause error) (WorkerProcess, error) { _ = child.Kill(); return nil, cause }
	if err = s.ConnectWorker(ctx, w, deadline); err != nil {
		return fail(err)
	}
	descriptor := w.DescriptorSnapshot()
	createPayload := CreateCommandPayload(descriptor.CreateCommand)
	interruptedCompactionSession := pendingCompactionDisclosure(s.compactionJournal, descriptor.RootActiveSessionID, createPayload)
	payload, err := json.Marshal(createPayload)
	if err != nil {
		return fail(err)
	}
	response, err := s.routeCommandTyped(ctx, w, "create", payload, time.Duration(RouteTimeout())*time.Millisecond, SupervisorInternal)
	if err != nil {
		return fail(fmt.Errorf("replay worker create: %w", err))
	}
	if err := s.finishWorkerCreateReplay(w, response, interruptedCompactionSession); err != nil {
		return fail(err)
	}
	return child, nil
}

func (s *Supervisor) finishWorkerCreateReplay(w *ResidentWorker, response DaemonResponse, interruptedCompactionSession string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if s.shuttingDown.Load() || w.route.End != WorkerLive || w.Descriptor.StopRequestedAt != nil || w.stopDescriptorRetired {
		return fmt.Errorf("worker relaunch interrupted by stop")
	}
	if !response.Success {
		message := "worker refused create replay"
		if response.Error != nil {
			message = *response.Error
		}
		return fmt.Errorf("replay worker create: %s", message)
	}
	if interruptedCompactionSession != "" {
		var replay struct {
			InterruptedCompactionPersisted bool `json:"interruptedCompactionPersisted"`
		}
		if data, marshalErr := json.Marshal(response.Data); marshalErr == nil {
			_ = json.Unmarshal(data, &replay)
		}
		consumePersistedCompactionDisclosure(s.compactionJournal, interruptedCompactionSession, replay.InterruptedCompactionPersisted, s.logLine)
	}
	summary, err := json.Marshal(response.Data)
	if err != nil {
		return fmt.Errorf("encode worker create replay summary: %w", err)
	}
	d := w.Descriptor
	sessionFile := sessionFileFromSummary(summary)
	noSession := d.CreateCommand.NoSession != nil && *d.CreateCommand.NoSession
	if !noSession && sessionFile == "" {
		return fmt.Errorf("session worker create replay returned no session file")
	}
	var created struct {
		ActiveSessionID string  `json:"activeSessionId"`
		SessionID       *string `json:"sessionId"`
	}
	_ = json.Unmarshal(summary, &created)
	if err := w.updateDescriptorLocked(func(current *WorkerDescriptor) error {
		current.Lifecycle = "ready"
		if sessionFile != "" {
			if created.ActiveSessionID != "" {
				current.RootActiveSessionID = created.ActiveSessionID
			}
			current.SessionFile = sessionFile
			if created.SessionID != nil {
				current.RootSessionID = created.SessionID
			}
		}
		return nil
	}, PersistWorker); err != nil {
		return err
	}
	w.transitionLocked(SessionCreated)
	if s.sessionBindings != nil {
		var file *string
		if w.Descriptor.SessionFile != "" {
			value := w.Descriptor.SessionFile
			file = &value
		}
		if err := s.RecordSessionBinding(w.WorkerID, w.Descriptor.RootSessionID, file); err != nil {
			return err
		}
	}
	return nil
}
func (s *Supervisor) RelaunchWorker(ctx context.Context, w *ResidentWorker) (WorkerProcess, error) {
	return s.relaunchWorker(ctx, w)
}

// RelaunchSupervised replaces a worker and makes sure every outcome has a monitor.
// A failed replacement is handed to the crash path unless shutdown has begun.
func (s *Supervisor) RelaunchSupervised(ctx context.Context, w *ResidentWorker, epoch uint64) error {
	if !w.monitorGeneration.IsCurrent(epoch) {
		return fmt.Errorf("worker relaunch superseded")
	}
	process, err := s.relaunchWorker(ctx, w)
	if err == nil {
		s.ContinueWorkerMonitor(w, process, epoch)
		return nil
	}
	if !s.isStopping(w) {
		w.mu.Lock()
		if w.monitorGeneration.IsCurrent(epoch) {
			w.spawnedAtMillis = 0
			w.mu.Unlock()
			s.ContinueWorkerMonitor(w, nil, epoch)
		} else {
			w.mu.Unlock()
		}
	}
	return err
}
func (s *Supervisor) RestartDelay(ms uint64) time.Duration {
	return time.Duration(ms) * time.Millisecond
}
func (s *Supervisor) PersistFailureCount(w *ResidentWorker, count uint32) {
	now := NowISO()
	_ = w.UpdateDescriptor(func(d *WorkerDescriptor) error {
		d.ConsecutiveFailures = uint64(count)
		d.LastFailureAt = &now
		return nil
	}, PersistWorker)
}
func settleGiveUpRecoveryJournal(home, path string, ownerGone bool) error {
	if !ownerGone {
		return nil
	}
	journal, err := OpenWorkerRecoveryJournal(home, path)
	if err != nil {
		return err
	}
	defer journal.Close()
	for _, record := range journal.GetLatest() {
		if record.Busy {
			if err := journal.Record(record.ActiveSessionID, record.SessionID, record.SessionFile, false, "worker_gave_up"); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Supervisor) GiveUpWorker(ctx context.Context, w *ResidentWorker) {
	descriptor := w.DescriptorSnapshot()
	if w.RouteState().StopRequested() || descriptor.StopRequestedAt != nil || s.shuttingDown.Load() || s.shutdownStarted.Load() {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if err := w.UpdateDescriptor(func(d *WorkerDescriptor) error {
		d.Lifecycle = "failed"
		d.LastFailureAt = &now
		return nil
	}, PersistWorker); err != nil {
		s.logLine(fmt.Sprintf("session worker %s give-up descriptor persist failed: %v", w.WorkerID, err))
	}
	pid := uint32(descriptor.PID)
	alive, aliveErr := IsProcessAlive(pid)
	var aliveProof *bool
	if aliveErr == nil && descriptor.PID <= uint64(^uint32(0)) {
		aliveProof = &alive
	}
	ownerGone := RecoveryJournalOwnerIsGone(aliveProof, descriptor.ProcessStartID, GetProcessStartID(pid))
	if ownerGone {
		if err := settleGiveUpRecoveryJournal(s.options.AgentDir, descriptor.RecoveryJournalPath, ownerGone); err != nil {
			s.logLine(fmt.Sprintf("session worker %s give-up journal settle failed: %v", w.WorkerID, err))
		}
	} else {
		s.logLine(fmt.Sprintf("session worker %s give-up journal preserved: owner death is unproven", w.WorkerID))
	}
	w.Transition(GiveUp)
	s.registry.Remove(w.WorkerID)
	s.registry.Forget(w.WorkerID)
	s.BroadcastHeartbeatsChanged()
	s.PassivateRosterWorker(ctx, w.WorkerID, descriptor.OwnerClientID != nil)
	s.reapAbandonedWorkers(ctx, w.WorkerID, descriptor.RootActiveSessionID)
	s.logLine(fmt.Sprintf("session worker %s failed after %d consecutive failures", w.WorkerID, descriptor.ConsecutiveFailures))
}

func (s *Supervisor) reapAbandonedWorkers(ctx context.Context, workerID, activeSessionID string) {
	protected := make(map[uint32]struct{})
	for _, resident := range s.registry.List() {
		pid := resident.DescriptorSnapshot().PID
		if pid != 0 && pid <= uint64(^uint32(0)) {
			protected[uint32(pid)] = struct{}{}
		}
	}
	targets := DiscoverSameSocketWorkers(s.options.SocketPath, protected, activeSessionID)
	if len(targets) == 0 {
		return
	}
	s.logLine(fmt.Sprintf("give-up sweep: %d leftover process(es) of session worker %s", len(targets), workerID))
	for _, target := range targets {
		outcome := StopReapTarget(ctx, target, reapTermGrace, reapKillVerify)
		s.logLine(fmt.Sprintf("give-up sweep: leftover worker pid %d (start id %s) of %s - %d", target.PID, target.StartID, workerID, outcome))
		if (outcome == ReapTerm || outcome == ReapKill) && target.WorkerSocket != "" {
			if info, err := os.Lstat(target.WorkerSocket); err == nil && info.Mode()&os.ModeSocket != 0 {
				_ = os.Remove(target.WorkerSocket)
			}
		}
	}
}
func (s *Supervisor) ArmWorkerMonitor(w *ResidentWorker, process WorkerProcess) {
	s.ContinueWorkerMonitor(w, process, w.monitorGeneration.Claim())
}
func (s *Supervisor) ContinueWorkerMonitor(w *ResidentWorker, process WorkerProcess, epoch uint64) {
	var orphan *OrphanGeneration
	if spawned, ok := process.(*SpawnedWorker); ok {
		orphan = spawned.Orphan
	}
	s.watchWorker(w, process, 0, orphan, epoch)
}
func (s *Supervisor) spawnMonitor(w *ResidentWorker, process WorkerProcess, adoptedPID uint64, orphan *OrphanGeneration) {
	s.watchWorker(w, process, adoptedPID, orphan, w.monitorGeneration.Claim())
}
func (s *Supervisor) watchWorker(w *ResidentWorker, process WorkerProcess, adoptedPID uint64, orphan *OrphanGeneration, epoch uint64) {
	go func() {
		ctx := context.Background()
		if process == nil && adoptedPID == 0 {
			decision := s.monitorExitDecision(w, epoch)
			if decision.Action != WorkerExitIntentional {
				HandleWorkerExit(ctx, s, w, epoch, decision)
			}
			return
		}
		status := "unknown"
		exitObserved := false
		if process != nil {
			waiter, ok := process.(interface{ Wait() error })
			if !ok {
				s.logLine("worker monitor has no wait handle")
				return
			}
			if err := waiter.Wait(); err == nil {
				status = "normal"
				exitObserved = true
			} else {
				status = "crash"
				var exitErr *exec.ExitError
				exitObserved = errors.As(err, &exitErr)
			}
		} else if adoptedPID != 0 {
			if adoptedPID > uint64(^uint32(0)) {
				status = "crash"
			} else if err := core.WaitForExit(ctx, int(adoptedPID)); err == nil {
				status = "crash"
				exitObserved = true
			} else {
				s.logLine(fmt.Sprintf("session worker %s: kernel exit watch unavailable (%v); polling liveness every 30s", w.WorkerID, err))
				for {
					alive, aliveErr := IsProcessAlive(uint32(adoptedPID))
					if aliveErr != nil {
						break
					}
					if !alive {
						status = "crash"
						exitObserved = true
						break
					}
					timer := time.NewTimer(30 * time.Second)
					select {
					case <-ctx.Done():
						timer.Stop()
						return
					case <-timer.C:
					}
				}
			}
		}
		if exitObserved && orphan != nil {
			core.ReapWorkerOrphanProcesses(s.options.AgentDir, orphan.Path, int(orphan.PID))
		}
		if process == nil && adoptedPID != 0 && w.DescriptorSnapshot().PID != adoptedPID {
			return
		}
		decision := s.monitorExitDecision(w, epoch)
		if decision.Action == WorkerExitIntentional {
			if !exitObserved {
				return
			}
			s.logLine(fmt.Sprintf("session worker %s stopped intentionally (status %s)", w.WorkerID, status))
		}
		HandleWorkerExit(ctx, s, w, epoch, decision)
	}()
}
func (s *Supervisor) monitorExitDecision(w *ResidentWorker, epoch uint64) WorkerExitDecision {
	d := w.DescriptorSnapshot()
	input := WorkerExitInput{
		StopRequested:     w.RouteState().StopRequested() || d.StopRequestedAt != nil,
		ShuttingDown:      s.shuttingDown.Load() || s.shutdownStarted.Load(),
		MonitorSuperseded: !w.monitorGeneration.IsCurrent(epoch),
	}
	return DecideWorkerExit(input, uint32(d.ConsecutiveFailures), w.SpawnedAtMillis(), uint64(time.Now().UnixMilli()), os.Getenv(RestartBackoffEnv))
}
func (s *Supervisor) CloseChildrenOfDeadParent(ctx context.Context, w *ResidentWorker) {
	s.closeChildrenOfDeadParent(ctx, w)
}
func (s *Supervisor) LogWorkerFailure(message string) { s.logLine("worker restart: " + message) }

var (
	_ WorkerConnectOperations       = (*Supervisor)(nil)
	_ WorkerSpawnOperations         = (*Supervisor)(nil)
	_ WorkerWatchOperations         = (*Supervisor)(nil)
	_ WorkerWriterPumpOperations    = (*Supervisor)(nil)
	_ WorkerReaderPumpOperations    = (*Supervisor)(nil)
	_ WorkerFrameDispatchOperations = (*Supervisor)(nil)
	_ WorkerStopOperations          = (*Supervisor)(nil)
	_ TombstonedStopOperations      = tombstonedOps{}
	_ PlainKillStopOperations       = plainKillOps{}
)

func (s *Supervisor) stopCleanupCallbacks(resident *ResidentWorker) StopCleanupCallbacks {
	return StopCleanupCallbacks{
		LiveSessionFiles: func() map[string]struct{} { return LiveSessionFiles(s.registry.SessionFiles()) },
		ResolveLedger:    func() (*RlmSpawnLedger, error) { return s.rlmSpawnLedgerFor(nil) },
		PersistDescriptor: func(value *StopCleanupDescriptor) error {
			resident.mu.Lock()
			defer resident.mu.Unlock()
			resident.Descriptor.StopRequestedAt = value.StopRequestedAt
			resident.Descriptor.ArchiveOnStop = value.ArchiveOnStop
			return PersistWorker(resident.DescriptorPath, resident.Descriptor)
		},
		TransitionStop:         func() { resident.Transition(RequestStop) },
		CaptureUsage:           appendDeletedChildUsageAmendments,
		RemoveSessionArtifacts: RemoveSessionArtifacts,
		Log:                    s.logLine,
	}
}
func (s *Supervisor) finalizeOwnedWorkerStop(_ context.Context, w *ResidentWorker) {
	FinalizeOwnedStop(s.stopCleanupCallbacks(w), w.DescriptorSnapshot().SessionFile)
}
func (s *Supervisor) finalizeArchivedWorkerStop(_ context.Context, w *ResidentWorker) bool {
	return FinalizeWorkerStop(s.stopCleanupCallbacks(w), w.DescriptorSnapshot().SessionFile, nil)
}

// persistStopTombstoneStop durably records the stop variant before routing it.
func (s *Supervisor) persistStopTombstoneStop(_ context.Context, resident *ResidentWorker, archive bool) error {
	resident.mu.Lock()
	if resident.stopDescriptorRetired {
		resident.mu.Unlock()
		return fmt.Errorf("session worker %s has already stopped", resident.WorkerID)
	}
	descriptor := resident.Descriptor
	cleanup := &StopCleanupDescriptor{SessionFile: descriptor.SessionFile, StopRequestedAt: descriptor.StopRequestedAt, ArchiveOnStop: descriptor.ArchiveOnStop}
	persist := func(value *StopCleanupDescriptor) error {
		oldAt, oldArchive := resident.Descriptor.StopRequestedAt, resident.Descriptor.ArchiveOnStop
		resident.Descriptor.StopRequestedAt, resident.Descriptor.ArchiveOnStop = value.StopRequestedAt, value.ArchiveOnStop
		if err := PersistWorker(resident.DescriptorPath, resident.Descriptor); err != nil {
			if oldAt != nil && oldArchive != nil && value.ArchiveOnStop != nil && *oldArchive == *value.ArchiveOnStop {
				resident.Descriptor.StopRequestedAt, resident.Descriptor.ArchiveOnStop = oldAt, oldArchive
				return nil
			}
			resident.Descriptor.StopRequestedAt, resident.Descriptor.ArchiveOnStop = oldAt, oldArchive
			return err
		}
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var err error
	if archive {
		err = PersistRootStopIntent(cleanup, now, persist)
	} else {
		err = PersistSessionStopIntent(cleanup, now, persist)
	}
	resident.mu.Unlock()
	if err == nil {
		resident.Transition(RequestStop)
	}
	return err
}
