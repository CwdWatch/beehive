package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	core "github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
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
	FinalizeArchivedWorkerStop(context.Context, *ResidentWorker) bool
	FinalizeOwnedWorkerStop(context.Context, *ResidentWorker)
	RetireWorkerAfterStop(context.Context, *ResidentWorker, bool) bool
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
		if ops.FinalizeArchivedWorkerStop(ctx, resident) && ops.RetireWorkerAfterStop(ctx, resident, false) {
			ops.LogWorkerStop("finished tombstoned kill stop")
		} else {
			ops.LogWorkerStop("tombstoned kill stop unsettled; descriptor retained")
		}
		return
	}
	if ops.WorkerIsClientOwned(resident) {
		ops.FinalizeOwnedWorkerStop(ctx, resident)
	}
	if ops.RetireWorkerAfterStop(ctx, resident, false) {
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
func TombstoneRLMChild(ctx context.Context, ops RLMChildTombstoneOperations, resident *ResidentWorker, childID, reason string) error {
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
	entry := ReadRLMSubagentDisplay(sessionDir)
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
	if _, err := WriteRLMSubagentDisplay(tombstone); err != nil {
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
	return WorkerConnectSpec{SocketPath: d.SocketPath, Token: d.AuthenticationToken, SupervisorGeneration: WorkerSupervisorPID(os.Getpid()), SupervisorSocketPath: s.options.SocketPath, WorkerInstanceID: d.WorkerInstanceID}, nil
}
func (s *Supervisor) BeginWorkerConnection(resident *ResidentWorker) uint64 {
	return resident.BeginConnection()
}
func (s *Supervisor) ConnectWorker(ctx context.Context, resident *ResidentWorker, deadline time.Time) error {
	return ConnectWorker(ctx, s, resident, deadline, false)
}
func (s *Supervisor) ConnectWorkerForStop(ctx context.Context, resident *ResidentWorker, deadline time.Time) error {
	return ConnectWorker(ctx, s, resident, deadline, true)
}
func (s *Supervisor) InstallAuthenticatedWorkerConnection(ctx context.Context, resident *ResidentWorker, epoch uint64, conn net.Conn, reader *types.PrivateFrameReader, peerCapable bool) error {
	pumpCtx, cancel := context.WithCancel(ctx)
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
	terminal := resident.Compaction().ObserveWorkerGone()
	if terminal == nil || s.compactionJournal == nil {
		return
	}
	descriptor := resident.DescriptorSnapshot()
	var sessionFile *string
	if descriptor.SessionFile != "" {
		sessionFile = &descriptor.SessionFile
	}
	record := TerminalCompactionRecord{Version: 1, Type: "terminal_compaction", ActiveSessionID: terminal.ActiveSessionID, SessionFile: sessionFile, Reason: terminal.Reason, DeclaredAt: NowISO()}
	if err := s.compactionJournal.Declare(record); err != nil {
		s.logLine(fmt.Sprintf("failed to journal terminal compaction for %s: %v", terminal.ActiveSessionID, err))
		return
	}
	s.noteCompactionAbortDeclared()
}
func (s *Supervisor) ResolvePendingWorkerReply(_ context.Context, resident *ResidentWorker, id string, reply WorkerRelay) {
	resident.ResolvePending(id, WorkerReply{Relayed: &reply})
}
func (s *Supervisor) ObserveWorkerCompactionEvent(_ context.Context, resident *ResidentWorker, active, kind string) error {
	switch kind {
	case "compaction_start":
		resident.Compaction().Arm(active, "worker compaction")
	case "compaction_end":
		resident.Compaction().ObserveEnd()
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
	return o.retireWorkerAfterStop(ctx, w, keep)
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
	o.publishSupervisorEvent(json.RawMessage(`{"type":"heartbeats_changed"}`))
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
	s.publishSupervisorEvent(json.RawMessage(`{"type":"heartbeats_changed"}`))
}
func (s *Supervisor) PassivateRosterWorkerForStop(ctx context.Context, w *ResidentWorker, ephemeral bool) {
	s.PassivateRosterWorker(ctx, w.WorkerID, ephemeral)
}
func (o stopOps) LogWorkerStop(message string) { o.logLine(message) }
func (s *Supervisor) stopWorkerLifecycle(ctx context.Context, w *ResidentWorker) error {
	return StopWorker(ctx, stopOps{s}, w)
}

type tombstonedOps struct{ stopOps }

func (o tombstonedOps) RetireWorkerAfterStop(ctx context.Context, w *ResidentWorker, keep bool) bool {
	if !o.retireWorkerAfterStop(ctx, w, keep) {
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
	if !o.RetireWorkerAfterStop(ctx, w, false) {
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
	return s.retireWorkerAfterStop(ctx, w, keep)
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
	core.ReapWorkerOrphanProcesses(*d.OrphanProcessJournalPath, int(pid))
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
			return false
		}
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
	s.reapDeadWorkerOrphans(ctx, w)
	return !alive
}

func (s *Supervisor) retireWorkerAfterStop(ctx context.Context, w *ResidentWorker, keepInterrupted bool) bool {
	if !s.stopProcessAfterStop(ctx, w) {
		return false
	}
	d := w.DescriptorSnapshot()
	noSession := d.CreateCommand.NoSession != nil && *d.CreateCommand.NoSession
	if keepInterrupted && !noSession {
		journal, openErr := OpenWorkerRecoveryJournal(d.RecoveryJournalPath)
		if openErr == nil {
			interrupted := false
			for _, record := range journal.GetLatest() {
				if record.Busy {
					interrupted = true
					break
				}
			}
			_ = journal.Close()
			if interrupted {
				_ = w.UpdateDescriptor(func(d *WorkerDescriptor) error { d.StopRequestedAt = nil; d.ArchiveOnStop = nil; return nil }, PersistWorker)
				return false
			}
		}
	}
	if d.PID <= uint64(^uint32(0)) {
		pid := uint32(d.PID)
		alive, err := IsProcessAlive(pid)
		current := GetProcessStartID(pid)
		if err == nil && RecoveryJournalOwnerIsGone(&alive, d.ProcessStartID, current) {
			_ = os.Remove(d.RecoveryJournalPath)
		}
	}
	if err := ClearIdentityPending(w.DescriptorPath); err != nil {
		s.logLine(fmt.Sprintf("failed to clear worker identity pending record: %v", err))
	}
	if err := os.Remove(w.DescriptorPath); err != nil && !os.IsNotExist(err) {
		return false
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
	orphanPath := ""
	if d.OrphanProcessJournalPath != nil {
		orphanPath = *d.OrphanProcessJournalPath
	}
	return WorkerSpawnSnapshot{Descriptor: workerProcessDescriptor(d), DescriptorPath: w.DescriptorPath, WorkerSocketPath: d.SocketPath, OrphanProcessJournalPath: orphanPath, WorkingDirectory: cwd, AgentDirectory: s.options.AgentDir, InternalEnvironment: WorkerLaunchEnv(s.options.AgentDir, s.options.SocketPath, valueOrEmpty(d.WorkerInstanceID), d), ClientEnvironment: clientEnv, Arguments: []string{"worker"}}, nil
}
func (s *Supervisor) PublishSpawnedWorkerDescriptor(_ context.Context, w *ResidentWorker, d WorkerProcessDescriptor) {
	w.mu.Lock()
	defer w.mu.Unlock()
	current := &w.Descriptor
	current.PID, current.ProcessStartID, current.OrphanProcessJournalPath, current.Lifecycle = d.PID, d.ProcessStartID, d.OrphanProcessJournalPath, d.Lifecycle
}
func (s *Supervisor) WorkerSpawnTime(w *ResidentWorker, at uint64) {
	w.mu.Lock()
	w.spawnedAtMillis = at
	w.mu.Unlock()
}
func (s *Supervisor) relaunchWorker(ctx context.Context, w *ResidentWorker) (WorkerProcess, error) {
	if w.RouteState().StopRequested() || s.shuttingDown.Load() {
		return nil, fmt.Errorf("worker relaunch interrupted by stop")
	}
	w.Transition(SessionReplaying)
	deadline := time.Now().Add(time.Duration(WorkerConnectTimeout()) * time.Millisecond)
	child, err := SpawnWorkerProcess(ctx, s, w, deadline, WorkerSpawnSynced)
	if err != nil {
		return nil, err
	}
	fail := func(cause error) (WorkerProcess, error) { _ = child.Kill(); return nil, cause }
	if err = s.ConnectWorker(ctx, w, deadline); err != nil {
		return fail(err)
	}
	payload, err := json.Marshal(CreateCommandPayload(w.DescriptorSnapshot().CreateCommand))
	if err != nil {
		return fail(err)
	}
	response, err := s.routeCommandTyped(ctx, w, "create", payload, time.Duration(RouteTimeout())*time.Millisecond, SupervisorInternal)
	if err != nil {
		return fail(fmt.Errorf("replay worker create: %w", err))
	}
	if !response.Success {
		message := "worker refused create replay"
		if response.Error != nil {
			message = *response.Error
		}
		return fail(fmt.Errorf("replay worker create: %s", message))
	}
	summary, err := json.Marshal(response.Data)
	if err != nil {
		return fail(fmt.Errorf("encode worker create replay summary: %w", err))
	}
	d := w.DescriptorSnapshot()
	sessionFile := sessionFileFromSummary(summary)
	noSession := d.CreateCommand.NoSession != nil && *d.CreateCommand.NoSession
	if !noSession && sessionFile == "" {
		return fail(fmt.Errorf("session worker create replay returned no session file"))
	}
	if sessionFile != "" {
		var created struct {
			ActiveSessionID string  `json:"activeSessionId"`
			SessionID       *string `json:"sessionId"`
		}
		_ = json.Unmarshal(summary, &created)
		if err := w.UpdateDescriptor(func(current *WorkerDescriptor) error {
			if created.ActiveSessionID != "" {
				current.RootActiveSessionID = created.ActiveSessionID
			} else {
				current.RootActiveSessionID = d.RootActiveSessionID
			}
			current.SessionFile = sessionFile
			if created.SessionID != nil {
				current.RootSessionID = created.SessionID
			}
			return nil
		}, PersistWorker); err != nil {
			return fail(err)
		}
	}
	w.Transition(SessionCreated)
	return child, nil
}
func (s *Supervisor) RelaunchWorker(ctx context.Context, w *ResidentWorker) (WorkerProcess, error) {
	return s.relaunchWorker(ctx, w)
}
func (s *Supervisor) RestartDelay(ms uint64) time.Duration {
	return time.Duration(ms) * time.Millisecond
}
func (s *Supervisor) NoteWorkerExited(reason string) { s.noteDaemonEvent("worker_exited", reason) }
func (s *Supervisor) PersistFailureCount(w *ResidentWorker, count uint32) {
	now := NowISO()
	_ = w.UpdateDescriptor(func(d *WorkerDescriptor) error {
		d.ConsecutiveFailures = uint64(count)
		d.LastFailureAt = &now
		return nil
	}, PersistWorker)
}
func (s *Supervisor) GiveUpWorker(_ context.Context, w *ResidentWorker) {
	w.Transition(GiveUp)
	_ = w.UpdateDescriptor(func(d *WorkerDescriptor) error { d.Lifecycle = "gave_up"; return nil }, PersistWorker)
}
func (s *Supervisor) ArmWorkerMonitor(w *ResidentWorker, process WorkerProcess) {
	pid := uint64(0)
	var orphan *OrphanGeneration
	if process != nil {
		pid = uint64(process.ID())
		if spawned, ok := process.(*SpawnedWorker); ok {
			orphan = spawned.Orphan
		}
	}
	s.spawnMonitor(w, process, pid, orphan)
}
func (s *Supervisor) spawnMonitor(w *ResidentWorker, process WorkerProcess, adoptedPID uint64, orphan *OrphanGeneration) {
	epoch := w.monitorGeneration.Claim()
	go func() {
		ctx := context.Background()
		if process == nil && adoptedPID == 0 {
			d := w.DescriptorSnapshot()
			input := WorkerExitInput{StopRequested: w.RouteState().StopRequested() || d.StopRequestedAt != nil, ShuttingDown: s.shuttingDown.Load() || s.shutdownStarted.Load(), MonitorSuperseded: !w.monitorGeneration.IsCurrent(epoch)}
			decision := DecideWorkerExit(input, uint32(d.ConsecutiveFailures), w.SpawnedAtMillis(), uint64(time.Now().UnixMilli()), "")
			HandleWorkerExit(ctx, s, w, decision)
			return
		}
		status := "unknown"
		if process != nil {
			waiter, ok := process.(interface{ Wait() error })
			if !ok {
				s.logLine("worker monitor has no wait handle")
				return
			}
			if err := waiter.Wait(); err == nil {
				status = "normal"
			} else {
				status = "crash"
			}
		} else {
			for {
				if s.shutdownStarted.Load() || w.RouteState().StopRequested() || !w.monitorGeneration.IsCurrent(epoch) {
					break
				}
				if adoptedPID == 0 || adoptedPID > uint64(^uint32(0)) {
					status = "crash"
					break
				}
				alive, err := IsProcessAlive(uint32(adoptedPID))
				if err == nil && !alive {
					status = "crash"
					break
				}
				d := w.DescriptorSnapshot()
				currentStart := GetProcessStartID(uint32(adoptedPID))
				if d.ProcessStartID != nil && currentStart != nil && *currentStart != *d.ProcessStartID {
					status = "crash"
					break
				}
				timer := time.NewTimer(2 * time.Second)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
		}
		if orphan != nil {
			d := w.DescriptorSnapshot()
			if d.PID == uint64(orphan.PID) && d.OrphanProcessJournalPath != nil && *d.OrphanProcessJournalPath == orphan.Path {
				s.reapDeadWorkerOrphans(ctx, w)
			}
		}
		d := w.DescriptorSnapshot()
		state := w.RouteState()
		input := WorkerExitInput{StopRequested: state.StopRequested() || d.StopRequestedAt != nil, ShuttingDown: s.shuttingDown.Load() || s.shutdownStarted.Load(), MonitorSuperseded: !w.monitorGeneration.IsCurrent(epoch)}
		decision := DecideWorkerExit(input, uint32(d.ConsecutiveFailures), w.SpawnedAtMillis(), uint64(time.Now().UnixMilli()), "")
		HandleWorkerExit(ctx, s, w, decision)
	}()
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
		NoteUsageCaptured:      s.noteDeletedChildUsageCaptured,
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
	descriptor := resident.Descriptor
	resident.mu.Unlock()
	cleanup := &StopCleanupDescriptor{SessionFile: descriptor.SessionFile, StopRequestedAt: descriptor.StopRequestedAt, ArchiveOnStop: descriptor.ArchiveOnStop}
	persist := func(value *StopCleanupDescriptor) error {
		resident.mu.Lock()
		defer resident.mu.Unlock()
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
	transition := func() { resident.Transition(RequestStop) }
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if archive {
		return PersistRootStopIntent(cleanup, now, persist, transition)
	}
	return PersistSessionStopIntent(cleanup, now, persist, transition)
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

