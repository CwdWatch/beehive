package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

// WakeRoute carries either the resident recovered for a passive session or the route's
// user-facing fallthrough error when no saved session can be matched.
type WakeRoute struct {
	Woken       *ResidentWorker
	Fallthrough string
}

// WakeSavedSession resolves a passive session by active id and delegates the actual
// replay/create operation to the supervisor's saved-session launcher.
func (s *Supervisor) WakeSavedSession(ctx context.Context, selector string) WakeRoute {
	if resident := s.registry.FindBySessionFile(selector); resident != nil {
		return WakeRoute{Woken: resident}
	}
	resident, err := s.wakeSavedTarget(ctx, selector)
	if err != nil {
		return WakeRoute{Fallthrough: err.Error()}
	}
	if resident == nil {
		return WakeRoute{Fallthrough: "unknown active session: " + selector}
	}
	return WakeRoute{Woken: resident}
}

// SavedSessionMessages reads and filters a stopped session's messages away from the async
// runtime, then returns the same reply tree used by a resident worker.
func SavedSessionMessages(sessionFile string, start int64, limit uint64, roles []string) (any, error) {
	query, err := NewSessionMessagesQuery(start, limit, roles)
	if err != nil {
		return nil, err
	}
	result, err := query.ReadFile(sessionFile)
	if err != nil {
		return nil, err
	}
	return result.IntoReply(), nil
}

// resolveLedgerChild follows the Rust deletion precedence: matching stem and child id,
// latest edge with the child id, then stem-only when no id was supplied.
func ResolveLedgerChild(edges []RlmLedgerEdge, selector string, childID *string) (string, string, bool) {
	stemMatch := func(edge RlmLedgerEdge) bool {
		return strings.TrimSuffix(filepath.Base(edge.Child), filepath.Ext(edge.Child)) == selector
	}
	if childID != nil {
		for _, edge := range edges {
			if stemMatch(edge) && edge.ChildID == *childID {
				return edge.ChildID, edge.Child, true
			}
		}
		for i := len(edges) - 1; i >= 0; i-- {
			if edges[i].ChildID == *childID {
				return edges[i].ChildID, edges[i].Child, true
			}
		}
		return "", "", false
	}
	for _, edge := range edges {
		if stemMatch(edge) {
			return edge.ChildID, edge.Child, true
		}
	}
	return "", "", false
}

// RevivedRuntimeMetadata preserves the identity needed to re-register an RLM child beneath
// its parent rather than exposing it as a top-level session.
func RevivedRuntimeMetadata(summary map[string]any) map[string]any {
	childID, ok := summary["rlmChildId"].(string)
	if !ok || childID == "" {
		return map[string]any{}
	}
	metadata := map[string]any{"kind": "subagent", "rlmChildId": childID}
	for _, key := range []string{"parentSessionId", "parentActiveSessionId"} {
		if value, ok := summary[key].(string); ok {
			metadata[key] = value
		}
	}
	return metadata
}

// FailUnsentRequest resolves a pending route with the retryable not-connected refusal when
// the worker writer proves that its frame never reached the socket.
func FailUnsentRequest(resident *ResidentWorker, requestID string) {
	if reply, ok := resident.Pending.Remove(requestID); ok {
		reply <- WorkerReply{NotConnected: true, Error: WorkerNotConnected}
	}
}

func (s *Supervisor) routeCommandTyped(ctx context.Context, resident *ResidentWorker, commandType string, payload json.RawMessage, timeout time.Duration, admission RouteAdmission) (DaemonResponse, error) {
	reply, err := s.routeCommand(ctx, resident, commandType, payload, timeout, admission)
	if err != nil {
		return DaemonResponse{}, err
	}
	return reply.Typed()
}
func (s *Supervisor) routeCommandReadyTyped(ctx context.Context, resident *ResidentWorker, commandType string, payload json.RawMessage, timeout time.Duration, admission RouteAdmission) (DaemonResponse, error) {
	reply, err := s.RouteCommandReady(ctx, resident, commandType, payload, timeout, admission)
	if err != nil {
		return DaemonResponse{}, err
	}
	return reply.Typed()
}
