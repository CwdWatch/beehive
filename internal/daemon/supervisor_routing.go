package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	RouteTimeoutMS         uint64 = 30_000
	SummaryTimeoutMS       uint64 = 5_000
	RouteTimeoutEnv               = "BEEHIVE_DAEMON_ROUTE_TIMEOUT_MS"
	WorkerRequestTimeoutMS uint64 = 24 * 60 * 60 * 1000
	WorkerNotConnected            = "Session worker is not connected"
)

// WorkerRouteError describes whether routing failed before a request could reach a worker.
// NotConnected is retryable because it proves the command was not enqueued; other failures
// may be ambiguous and must not be retried automatically.
type WorkerRouteError uint8

const (
	WorkerRouteNotConnected WorkerRouteError = iota
	WorkerRouteTimedOut
	WorkerRouteSocketClosed
)

func (e WorkerRouteError) Error() string {
	switch e {
	case WorkerRouteNotConnected:
		return WorkerNotConnected
	case WorkerRouteTimedOut:
		return "Session worker timed out"
	case WorkerRouteSocketClosed:
		return "Daemon worker socket closed"
	}
	return "unknown worker route error"
}
func IsWorkerRouteError(err error, target WorkerRouteError) bool {
	var routeErr WorkerRouteError
	return errors.As(err, &routeErr) && routeErr == target
}

func RouteTimeout() uint64 {
	raw := strings.TrimSpace(os.Getenv(RouteTimeoutEnv))
	n, err := strconv.ParseUint(raw, 10, 64)
	if err == nil && n > 0 {
		return n
	}
	return RouteTimeoutMS
}

// ClientRouteTimeout gives turn-long operations the worker-request budget.
func ClientRouteTimeout(commandType string) uint64 {
	switch commandType {
	case "prompt_and_wait", "wait_for_idle", "wait_for_headless_completion", "compact", "navigate_tree":
		return WorkerRequestTimeoutMS
	default:
		return RouteTimeout()
	}
}

// routeCommand routes one request through the resident's bounded worker channel. This follows
// the supervisor protocol's admission rules: client saturation is an overload response, while
// supervisor traffic waits for capacity within its deadline.
func (s *Supervisor) routeCommand(ctx context.Context, resident *ResidentWorker, commandType string, payload json.RawMessage, timeout time.Duration, admission RouteAdmission) (WorkerReply, error) {
	deadline := time.Now().Add(timeout)
	// These fields are supplied by the resident/worker transport owner in the complete daemon.
	permit, err := resident.Inflight.Acquire(ctx, admission == ClientRequest, deadline)
	if err != nil {
		if admission == ClientRequest && errors.Is(err, ErrWorkerOverloaded) {
			s.noteDaemonEvent("worker_overloaded", "")
			return overloadedResponse(commandType, resident.WorkerID), nil
		}
		return WorkerReply{}, fmt.Errorf("%w", WorkerRouteTimedOut)
	}
	defer permit.Release()
	if admission == ClientRequest && resident.RouteState.Retired() {
		return WorkerReply{}, WorkerRouteNotConnected
	}
	requestID := NewRequestID()
	reply := resident.Pending.Insert(requestID)
	request := WorkerRequest{RequestID: requestID, CommandType: commandType, Payload: payload}
	select {
	case resident.CommandChannel <- request:
	case <-ctx.Done():
		resident.Pending.Remove(requestID)
		return WorkerReply{}, WorkerRouteTimedOut
	default:
		if admission == ClientRequest {
			resident.Pending.Remove(requestID)
			s.noteDaemonEvent("worker_overloaded", "")
			return overloadedResponse(commandType, resident.WorkerID), nil
		}
		timer := time.NewTimer(time.Until(deadline))
		defer timer.Stop()
		select {
		case resident.CommandChannel <- request:
		case <-timer.C:
			resident.Pending.Remove(requestID)
			return WorkerReply{}, WorkerRouteTimedOut
		case <-ctx.Done():
			resident.Pending.Remove(requestID)
			return WorkerReply{}, WorkerRouteTimedOut
		}
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case result, ok := <-reply:
		if !ok {
			return WorkerReply{}, WorkerRouteSocketClosed
		}
		if result.NotConnected {
			return WorkerReply{}, WorkerRouteNotConnected
		}
		return result, nil
	case <-timer.C:
		resident.Pending.Remove(requestID)
		return WorkerReply{}, WorkerRouteTimedOut
	case <-ctx.Done():
		resident.Pending.Remove(requestID)
		return WorkerReply{}, WorkerRouteTimedOut
	}
}

// RouteCommandReady waits out an in-flight replacement and retries only failures that prove
// the command was never sent. Retired and stopping workers are never revived by this path.
func (s *Supervisor) RouteCommandReady(ctx context.Context, resident *ResidentWorker, commandType string, payload json.RawMessage, timeout time.Duration, admission RouteAdmission) (WorkerReply, error) {
	deadline := time.Now().Add(timeout)
	for {
		if err := resident.RouteState.WaitReady(ctx, deadline); err != nil {
			return WorkerReply{}, err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return WorkerReply{}, WorkerRouteTimedOut
		}
		reply, err := s.routeCommand(ctx, resident, commandType, payload, remaining, admission)
		if IsWorkerRouteError(err, WorkerRouteNotConnected) && time.Now().Before(deadline) && !resident.RouteState.Retired() && !s.isStopping(resident) {
			continue
		}
		return reply, err
	}
}

// SplicedClientLine preserves the worker's serialized response bytes while replacing its id.
func SplicedClientLine(commandID string, workerPayload []byte) []byte {
	id, _ := json.Marshal(commandID)
	line := make([]byte, 0, len(commandID)+len(workerPayload)+10)
	line = append(line, []byte(`{"id":`)...)
	line = append(line, id...)
	line = append(line, ',')
	if len(workerPayload) > 0 && workerPayload[0] == '{' {
		line = append(line, workerPayload[1:]...)
	} else {
		line = append(line, workerPayload...)
	}
	return append(line, '\n')
}
