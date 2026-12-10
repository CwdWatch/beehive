package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/csmoke66/beehive/internal/types"
	"github.com/google/uuid"
)

const (
	MaxConsecutiveFailures uint32 = 5
	StableLifetimeMS       uint64 = 30_000
	BaseRestartBackoffMS   uint64 = 250
	MaxRestartBackoffMS    uint64 = 30_000
	RestartBackoffEnv             = "BEEHIVE_DAEMON_RESTART_BACKOFF_BASE_MS"
)

// NextFailureCount resets to one after a worker proves stable for the configured lifetime.
func NextFailureCount(current uint32, spawnedAtMS, nowMS uint64) uint32 {
	if spawnedAtMS > 0 && nowMS >= spawnedAtMS && nowMS-spawnedAtMS >= StableLifetimeMS {
		return 1
	}
	return current + 1
}

// RestartBackoffMS applies the capped exponential crash-loop delay.
func RestartBackoffMS(failures uint32, override string) uint64 {
	base := BaseRestartBackoffMS
	if n, err := strconv.ParseUint(strings.TrimSpace(override), 10, 64); err == nil && n > 0 {
		base = n
	}
	shift := failures
	if shift > 0 {
		shift--
	}
	if shift > 7 {
		shift = 7
	}
	if base > MaxRestartBackoffMS>>shift {
		return MaxRestartBackoffMS
	}
	delay := base << shift
	if delay > MaxRestartBackoffMS {
		return MaxRestartBackoffMS
	}
	return delay
}

// SupervisionFailure captures the crash-loop bookkeeping performed after an
// observed worker exit. GiveUp is true once the consecutive failure cap is crossed.
type SupervisionFailure struct {
	Consecutive uint32
	BackoffMS   uint64
	GiveUp      bool
}

// RecordWorkerFailure advances the restart state for one observed crash.
func RecordWorkerFailure(current uint32, spawnedAtMS, nowMS uint64, override string) SupervisionFailure {
	next := NextFailureCount(current, spawnedAtMS, nowMS)
	return SupervisionFailure{Consecutive: next, BackoffMS: RestartBackoffMS(next, override), GiveUp: next > MaxConsecutiveFailures}
}

// WorkerExitInput is the immutable observation used to decide whether an exit is
// intentional, stale, terminal, or eligible for restart.
type WorkerExitInput struct {
	StopRequested     bool
	ShuttingDown      bool
	MonitorSuperseded bool
}

type WorkerExitAction uint8

const (
	WorkerExitIntentional WorkerExitAction = iota
	WorkerExitSuperseded
	WorkerExitGiveUp
	WorkerExitRestart
)

type WorkerExitDecision struct {
	Action  WorkerExitAction
	Failure SupervisionFailure
}

// DecideWorkerExit applies the watch-loop fences before crash bookkeeping. A
// superseded monitor never mutates failure state; an intentional stop never restarts.
func DecideWorkerExit(input WorkerExitInput, currentFailures uint32, spawnedAtMS, nowMS uint64, override string) WorkerExitDecision {
	if input.StopRequested || input.ShuttingDown {
		return WorkerExitDecision{Action: WorkerExitIntentional}
	}
	if input.MonitorSuperseded {
		return WorkerExitDecision{Action: WorkerExitSuperseded}
	}
	failure := RecordWorkerFailure(currentFailures, spawnedAtMS, nowMS, override)
	if failure.GiveUp {
		return WorkerExitDecision{Action: WorkerExitGiveUp, Failure: failure}
	}
	return WorkerExitDecision{Action: WorkerExitRestart, Failure: failure}
}

// WorkerMonitorGeneration is the synchronous ownership fence for successive
// watchers attached to one resident. Claim before scheduling the goroutine.
type WorkerMonitorGeneration struct{ epoch atomic.Uint64 }

func (g *WorkerMonitorGeneration) Claim() uint64               { return g.epoch.Add(1) }
func (g *WorkerMonitorGeneration) IsCurrent(epoch uint64) bool { return g.epoch.Load() == epoch }

// WorkerWatchOperations are the ordered crash-path effects performed only by
// the monitor that still owns the resident generation.
type WorkerWatchOperations interface {
	FinishIntentionalWorkerExit(context.Context, *ResidentWorker, uint64)
	CloseChildrenOfDeadParent(context.Context, *ResidentWorker)
	PersistFailureCount(*ResidentWorker, uint32)
	GiveUpWorker(context.Context, *ResidentWorker)
	RestartDelay(uint64) time.Duration
	RelaunchWorker(context.Context, *ResidentWorker) (WorkerProcess, error)
	ContinueWorkerMonitor(*ResidentWorker, WorkerProcess, uint64)
	LogWorkerFailure(string)
}

// HandleWorkerExit executes crash recovery after the caller has observed the
// process exit. Stopped and superseded generations return before crash bookkeeping.
func HandleWorkerExit(ctx context.Context, ops WorkerWatchOperations, resident *ResidentWorker, epoch uint64, decision WorkerExitDecision) {
	switch decision.Action {
	case WorkerExitIntentional:
		ops.FinishIntentionalWorkerExit(ctx, resident, epoch)
		return
	case WorkerExitSuperseded:
		return
	case WorkerExitGiveUp:
		ops.CloseChildrenOfDeadParent(ctx, resident)
		ops.PersistFailureCount(resident, decision.Failure.Consecutive)
		ops.GiveUpWorker(ctx, resident)
		return
	case WorkerExitRestart:
		ops.CloseChildrenOfDeadParent(ctx, resident)
		ops.PersistFailureCount(resident, decision.Failure.Consecutive)
		timer := time.NewTimer(ops.RestartDelay(decision.Failure.BackoffMS))
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if !resident.monitorGeneration.IsCurrent(epoch) {
			return
		}
		child, err := ops.RelaunchWorker(ctx, resident)
		if err != nil {
			if !resident.monitorGeneration.IsCurrent(epoch) {
				return
			}
			ops.LogWorkerFailure(err.Error())
			resident.MarkSpawnedAt(0)
			ops.ContinueWorkerMonitor(resident, nil, epoch)
			return
		}
		ops.ContinueWorkerMonitor(resident, child, epoch)
	}
}

// OrphanGeneration is immutable cleanup identity for one worker process lifetime.
type OrphanGeneration struct {
	PID  uint32
	Path string
}

func OrphanGenerationFromDescriptor(pid uint64, path *string) *OrphanGeneration {
	if pid > uint64(^uint32(0)) || path == nil {
		return nil
	}
	return &OrphanGeneration{PID: uint32(pid), Path: *path}
}

type OrphanProcessReaper func(path string, pid uint32)

// SpawnedWorker keeps the process handle and its cleanup journal generation
// together so a descriptor replacement cannot redirect cleanup to another child.
type SpawnedWorker struct {
	Child  WorkerProcess
	Orphan *OrphanGeneration
	Reap   OrphanProcessReaper
}

func (w *SpawnedWorker) ID() uint32 {
	if w == nil || w.Child == nil {
		return 0
	}
	return w.Child.ID()
}
func (w *SpawnedWorker) Kill() error {
	if err := w.Child.Kill(); err != nil {
		return err
	}
	if w.Orphan != nil && w.Reap != nil {
		w.Reap(w.Orphan.Path, w.Orphan.PID)
	}
	return nil
}

// WorkerConnectSpec is the descriptor snapshot required to authenticate one
// transport generation. The supervisor process identity is captured per attempt.
type WorkerConnectSpec struct {
	SocketPath           string
	Token                string
	SupervisorGeneration string
	SupervisorSocketPath string
}
type WorkerConnectOperations interface {
	WorkerConnectSpec(context.Context, *ResidentWorker) (WorkerConnectSpec, error)
	BeginWorkerConnection(*ResidentWorker) uint64
	InstallAuthenticatedWorkerConnection(context.Context, *ResidentWorker, uint64, net.Conn, *types.PrivateFrameReader, bool) error
	WorkerConnectionFailed(context.Context, *ResidentWorker, uint64)
	WorkerStderrLogPath(*ResidentWorker) string
}

func (s *Supervisor) WorkerStderrLogPath(resident *ResidentWorker) string {
	return workerLogPath(s.options.AgentDir, resident.WorkerID)
}

// ConnectWorker dials the worker private socket, performs the worker_auth frame
// exchange under the connect/auth deadline, then hands the authenticated stream
// to its reader/writer pumps. Until install succeeds this function owns the socket.
func ConnectWorker(ctx context.Context, ops WorkerConnectOperations, resident *ResidentWorker, connectDeadline time.Time, authFloor bool) error {
	spec, err := ops.WorkerConnectSpec(ctx, resident)
	if err != nil {
		return err
	}
	var dialCtx context.Context
	var cancel context.CancelFunc
	if !authFloor {
		remaining := time.Until(connectDeadline)
		if remaining <= 0 {
			return errors.New("worker connect timed out")
		}
		dialCtx, cancel = context.WithTimeout(ctx, remaining)
	} else {
		dialCtx, cancel = context.WithCancel(ctx)
	}
	defer cancel()
	conn, err := types.ConnectTransport(dialCtx, spec.SocketPath)
	if err != nil {
		return fmt.Errorf("connect worker socket %s: %w", spec.SocketPath, err)
	}
	return connectWorkerOnConn(ctx, ops, resident, spec, conn, connectDeadline, authFloor)
}

type workerHandshakeError struct {
	message string
	cause   error
}

func (e workerHandshakeError) Error() string { return e.message }
func (e workerHandshakeError) Unwrap() error { return e.cause }

// connectWorkerOnConn performs the worker greeting and authentication exchange
// on an established stream. The greeting must be consumed before sending commands.
func connectWorkerOnConn(ctx context.Context, ops WorkerConnectOperations, resident *ResidentWorker, spec WorkerConnectSpec, conn net.Conn, connectDeadline time.Time, authFloor bool) error {
	installed := false
	defer func() {
		if !installed {
			_ = conn.Close()
		}
	}()
	remaining := time.Until(connectDeadline)
	budget := remaining
	if authFloor && budget < time.Duration(WorkerAuthFloorMS)*time.Millisecond {
		budget = time.Duration(WorkerAuthFloorMS) * time.Millisecond
	}
	if budget <= 0 {
		return errors.New("worker connect timed out")
	}
	if err := conn.SetDeadline(time.Now().Add(budget)); err != nil {
		return err
	}
	epoch := ops.BeginWorkerConnection(resident)
	handshakeError := func(err error, fallback string) error {
		ops.WorkerConnectionFailed(ctx, resident, epoch)
		var netErr net.Error
		var message string
		switch {
		case ctx.Err() != nil:
			return fmt.Errorf("%s: %w", fallback, err)
		case errors.As(err, &netErr) && netErr.Timeout():
			message = fmt.Sprintf("session worker %s did not come up in time", resident.WorkerID)
		case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.ErrClosedPipe), errors.Is(err, net.ErrClosed):
			message = fmt.Sprintf("session worker %s exited before its handshake finished", resident.WorkerID)
		default:
			return fmt.Errorf("%s: %w", fallback, err)
		}
		return notReadyWorkerError(workerHandshakeError{message: message, cause: err}, ops.WorkerStderrLogPath(resident))
	}
	reader := types.NewPrivateFrameReader(conn, types.DefaultPrivateFrameLimits)
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stopCancel()
	hello, ok, err := reader.ReadFrame()
	if err != nil {
		return handshakeError(err, "read worker hello")
	}
	if !ok {
		return handshakeError(io.EOF, "read worker hello")
	}
	var helloHeader WorkerFrameHeader
	if err := json.Unmarshal(hello.Header, &helloHeader); err != nil {
		ops.WorkerConnectionFailed(ctx, resident, epoch)
		return fmt.Errorf("decode worker hello header: %w", err)
	}
	if helloHeader.OutboundType != "daemon_hello" {
		ops.WorkerConnectionFailed(ctx, resident, epoch)
		return fmt.Errorf("unexpected worker greeting %q", helloHeader.OutboundType)
	}
	var helloPayload struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(hello.Payload, &helloPayload); err != nil {
		ops.WorkerConnectionFailed(ctx, resident, epoch)
		return fmt.Errorf("decode worker hello payload: %w", err)
	}
	if helloPayload.Type != "daemon_hello" {
		ops.WorkerConnectionFailed(ctx, resident, epoch)
		return fmt.Errorf("unexpected worker greeting payload %q", helloPayload.Type)
	}
	requestID := uuid.NewString()
	pid := os.Getpid()
	if spec.SupervisorGeneration == "" {
		spec.SupervisorGeneration = WorkerSupervisorPID(pid)
	}
	startID := GetProcessStartID(uint32(pid))
	command := map[string]any{"token": spec.Token, "supervisorGeneration": spec.SupervisorGeneration, "supervisorPid": pid, "supervisorProcessStartId": startID, "supervisorSocketPath": spec.SupervisorSocketPath, "workerInstanceId": nil}
	payload, err := json.Marshal(command)
	if err != nil {
		ops.WorkerConnectionFailed(ctx, resident, epoch)
		return err
	}
	header, _ := json.Marshal(map[string]string{"kind": "command", "requestId": requestID, "commandType": "worker_auth"})
	frame, err := types.EncodePrivateFrame(header, payload, types.DefaultPrivateFrameLimits)
	if err != nil {
		ops.WorkerConnectionFailed(ctx, resident, epoch)
		return err
	}
	if _, err = conn.Write(frame); err != nil {
		return handshakeError(err, "send worker authentication")
	}
	var responsePayload []byte
	for {
		received, ok, readErr := reader.ReadFrame()
		if readErr != nil {
			return handshakeError(readErr, "read worker authentication")
		}
		if !ok {
			return handshakeError(io.EOF, "read worker authentication")
		}
		var frameHeader WorkerFrameHeader
		if json.Unmarshal(received.Header, &frameHeader) != nil {
			continue
		}
		if frameHeader.OutboundType == "response" && frameHeader.RequestID == requestID {
			responsePayload = received.Payload
			break
		}
	}
	var body struct {
		Command string `json:"command"`
		Success bool   `json:"success"`
		Error   string `json:"error"`
		Data    struct {
			Capabilities []string `json:"capabilities"`
		} `json:"data"`
	}
	if err := json.Unmarshal(responsePayload, &body); err != nil {
		ops.WorkerConnectionFailed(ctx, resident, epoch)
		return fmt.Errorf("decode worker authentication response: %w", err)
	}
	if body.Command != "worker_auth" || !body.Success {
		ops.WorkerConnectionFailed(ctx, resident, epoch)
		message := body.Error
		if message == "" {
			message = "authentication refused"
		}
		return fmt.Errorf("worker authentication failed: %s", message)
	}
	capable := false
	for _, capability := range body.Data.Capabilities {
		if capability == "direct_peer_transport" {
			capable = true
			break
		}
	}
	stopCancel()
	if err := conn.SetDeadline(time.Time{}); err != nil {
		ops.WorkerConnectionFailed(ctx, resident, epoch)
		return err
	}
	if err := ops.InstallAuthenticatedWorkerConnection(ctx, resident, epoch, conn, reader, capable); err != nil {
		ops.WorkerConnectionFailed(ctx, resident, epoch)
		return err
	}
	installed = true
	return nil
}

// WorkerSupervisorPID formats the stable supervisor generation token used by
// the worker's peer-transport authentication fence.
func WorkerSupervisorPID(pid int) string { return "sup:" + strconv.Itoa(pid) }
