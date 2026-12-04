package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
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
func ClientRouteTimeout(command DaemonCommand) uint64 {
	switch command.Type {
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
	resident.mu.Lock()
	commandChannel := resident.commandChannel
	resident.mu.Unlock()
	if commandChannel == nil {
		return WorkerReply{}, WorkerRouteNotConnected
	}
	return s.routeCommandOn(ctx, resident, commandChannel, commandType, payload, timeout, admission)
}

// routeCommandOn routes over an explicit worker channel, used for the handshake's private
// channel as well as a resident's installed channel.
func (s *Supervisor) routeCommandOn(ctx context.Context, resident *ResidentWorker, commandChannel chan WorkerRequest, commandType string, payload json.RawMessage, timeout time.Duration, admission RouteAdmission) (WorkerReply, error) {
	deadline := time.Now().Add(timeout)
	// Admission covers queued plus unresolved requests, independently of the channel depth.
	acquire := func() bool {
		timer := time.NewTimer(time.Until(deadline))
		defer timer.Stop()
		select {
		case resident.inflight <- struct{}{}:
			return true
		case <-ctx.Done():
			return false
		case <-timer.C:
			return false
		}
	}
	acquired := false
	if admission == ClientRequest {
		select {
		case resident.inflight <- struct{}{}:
			acquired = true
		default:
		}
		if !acquired {
			s.noteDaemonEvent("worker_overloaded", "")
			return workerOverloadedResponse(commandType, resident.WorkerID), nil
		}
	} else if acquire() {
		acquired = true
	}
	if !acquired {
		return WorkerReply{}, WorkerRouteTimedOut
	}
	defer func() { <-resident.inflight }()
	if admission == ClientRequest && resident.RouteState().Retired() {
		return WorkerReply{}, WorkerRouteNotConnected
	}
	requestID := uuid.NewString()
	reply, registered := resident.RegisterPending(requestID)
	if !registered {
		return WorkerReply{}, WorkerRouteTimedOut
	}
	request := WorkerRequest{RequestID: requestID, CommandType: commandType, Payload: payload}
	sent := false
	select {
	case commandChannel <- request:
		sent = true
	default:
	}
	if !sent {
		if admission == ClientRequest {
			resident.CancelPending(requestID)
			s.noteDaemonEvent("worker_overloaded", "")
			return workerOverloadedResponse(commandType, resident.WorkerID), nil
		}
		timer := time.NewTimer(time.Until(deadline))
		defer timer.Stop()
		select {
		case commandChannel <- request:
			sent = true
		case <-ctx.Done():
			resident.CancelPending(requestID)
			return WorkerReply{}, WorkerRouteTimedOut
		case <-timer.C:
			resident.CancelPending(requestID)
			return WorkerReply{}, WorkerRouteTimedOut
		}
	}
	_ = sent
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case result, ok := <-reply:
		if !ok {
			return WorkerReply{}, WorkerRouteSocketClosed
		}
		if response, err := result.TypedResponse(); err == nil {
			var typed DaemonResponse
			if json.Unmarshal(response, &typed) == nil && !typed.Success && typed.Error != nil && *typed.Error == WorkerNotConnected {
				return WorkerReply{}, WorkerRouteNotConnected
			}
		}
		return result, nil
	case <-ctx.Done():
		resident.CancelPending(requestID)
		return WorkerReply{}, WorkerRouteTimedOut
	case <-timer.C:
		resident.CancelPending(requestID)
		return WorkerReply{}, WorkerRouteTimedOut
	}
}

func workerOverloadedResponse(commandType, workerID string) WorkerReply {
	response := responseFailure(nil, commandType, "Session worker "+workerID+" is overloaded; retry later", map[string]any{"code": "worker_overloaded"})
	payload, _ := json.Marshal(response)
	return WorkerReply{Typed: payload}
}

// RouteCommandReady waits out an in-flight replacement and retries only failures that prove
// the command was never sent. Retired and stopping workers are never revived by this path.
func (s *Supervisor) RouteCommandReady(ctx context.Context, resident *ResidentWorker, commandType string, payload json.RawMessage, timeout time.Duration, admission RouteAdmission) (WorkerReply, error) {
	deadline := time.Now().Add(timeout)
	for {
		if err := s.awaitRouteReady(ctx, resident, deadline); err != nil {
			return WorkerReply{}, err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return WorkerReply{}, WorkerRouteTimedOut
		}
		reply, err := s.routeCommand(ctx, resident, commandType, payload, remaining, admission)
		if IsWorkerRouteError(err, WorkerRouteNotConnected) && time.Now().Before(deadline) && !resident.RouteState().Retired() && !resident.RouteState().StopRequested() {
			continue
		}
		return reply, err
	}
}

// awaitRouteReady blocks for the live-and-created route state and fails immediately when the
// worker is retired or stopping; deadline expiration is a distinct route timeout.
func (s *Supervisor) awaitRouteReady(ctx context.Context, resident *ResidentWorker, deadline time.Time) error {
	updates, stop := resident.WatchRouteState()
	defer stop()
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	for {
		select {
		case state, ok := <-updates:
			if !ok {
				return WorkerRouteNotConnected
			}
			if state.Connected && state.SessionReady {
				return nil
			}
			if state.Retired() || state.StopRequested() {
				return WorkerRouteNotConnected
			}
		case <-ctx.Done():
			return WorkerRouteNotConnected
		case <-timer.C:
			return WorkerRouteTimedOut
		}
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
	unknown := unknownActiveSession(selector)
	outcome := s.wakeSavedTarget(ctx, unknown, selector, nil)
	switch outcome.Kind {
	case WakeOutcomeWoken:
		return WakeRoute{Woken: outcome.Resident}
	case WakeOutcomeUnknown:
		rosterOutcome, found := s.wakeRosterSession(ctx, selector)
		if found {
			if rosterOutcome.Kind == WakeOutcomeWoken {
				return WakeRoute{Woken: rosterOutcome.Resident}
			}
			if rosterOutcome.Kind == WakeOutcomeFailed {
				return WakeRoute{Fallthrough: rosterOutcome.Message}
			}
		}
		return WakeRoute{Fallthrough: unknown}
	default:
		return WakeRoute{Fallthrough: outcome.Message}
	}
}

// wakeRosterSession revives a passive roster row using its durable transcript path and RLM
// identity. Existing residents are reused; a concurrent launch joins the session-file owner.
func (s *Supervisor) wakeRosterSession(ctx context.Context, selector string) (WakeOutcome, bool) {
	rows := s.roster.ByActiveSessionID(selector)
	files := make([]string, 0, len(rows))
	for _, row := range rows {
		if file, ok := row.Summary["sessionFile"].(string); ok && file != "" {
			files = append(files, file)
		}
	}
	sort.Strings(files)
	uniqueFiles := files[:0]
	for _, file := range files {
		if len(uniqueFiles) == 0 || uniqueFiles[len(uniqueFiles)-1] != file {
			uniqueFiles = append(uniqueFiles, file)
		}
	}
	if len(uniqueFiles) == 0 {
		return WakeOutcome{}, false
	}
	sessionFile := uniqueFiles[0]
	// Use the matching row, not an arbitrary row sharing the selector, for its durable child
	// identity. The selector is the active ID; the session path is the actual launch key.
	var summary map[string]any
	for _, row := range rows {
		if row.Summary["sessionFile"] == sessionFile {
			summary = row.Summary
			break
		}
	}
	if summary == nil {
		return WakeOutcome{}, false
	}
	depth := uint64(0)
	switch n := summary["rlmDepth"].(type) {
	case uint64:
		depth = n
	case uint32:
		depth = uint64(n)
	case int:
		if n > 0 {
			depth = uint64(n)
		}
	case float64:
		if n > 0 {
			depth = uint64(n)
		}
	}
	cwd := "/"
	if info, ok := ReadSessionInfo(sessionFile); ok && info.CWD != "" {
		cwd = info.CWD
	}
	payload, err := json.Marshal(map[string]any{
		"id": nil, "sessionPath": sessionFile, "continueRecent": false, "noSession": nil,
		"name": nil, "config": map[string]any{"cwd": cwd, "rlmDepth": depth},
		"telemetryDisabled": nil, "runtimeMetadata": revivedRuntimeMetadata(summary),
		"lifecycle": nil, "env": nil, "launchEnv": nil,
	})
	if err != nil {
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: err.Error()}, true
	}
	create := DaemonCommand{Type: "create", Payload: payload}
	if resident := s.registry.FindBySessionFile(sessionFile); resident != nil {
		return WakeOutcome{Kind: WakeOutcomeWoken, Resident: resident}, true
	}
	// Launch independently of the caller's route deadline. The route bounds only its wait;
	// the detached launch can still register and be joined by a subsequent request.
	type launchResult struct {
		resident *ResidentWorker
		summary  any
		err      error
	}
	launched := make(chan launchResult, 1)
	go func() {
		resident, createSummary, launchErr := s.launchWorker(context.WithoutCancel(ctx), &create, nil, RosterFamilySeedRegistration)
		launched <- launchResult{resident: resident, summary: createSummary, err: launchErr}
	}()
	timer := time.NewTimer(time.Duration(RouteTimeoutMS) * time.Millisecond)
	defer timer.Stop()
	select {
	case result := <-launched:
		if result.err == nil {
			s.refreshRosterEntry(ctx, result.resident)
			return WakeOutcome{Kind: WakeOutcomeWoken, Resident: result.resident}, true
		}
		if resident := s.registry.FindBySessionFile(sessionFile); resident != nil {
			return WakeOutcome{Kind: WakeOutcomeWoken, Resident: resident}, true
		}
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: result.err.Error()}, true
	case <-timer.C:
		if resident := s.registry.FindBySessionFile(sessionFile); resident != nil {
			return WakeOutcome{Kind: WakeOutcomeWoken, Resident: resident}, true
		}
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: "the revival launch exceeded the route budget; retry the command"}, true
	case <-ctx.Done():
		return WakeOutcome{Kind: WakeOutcomeFailed, Message: ctx.Err().Error()}, true
	}
}

// SavedSessionMessages reads and filters a stopped session's messages away from the async
// runtime, then returns the same reply tree used by a resident worker.
func savedSessionMessages(sessionFile string, start int64, limit uint64, roles []string) (any, error) {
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
func resolveLedgerChild(edges []RlmLedgerEdge, selector string, childID *string) (string, string, bool) {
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
func revivedRuntimeMetadata(summary map[string]any) map[string]any {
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
	id := requestID
	response := responseFailure(&id, "route", WorkerNotConnected, nil)
	payload, err := json.Marshal(response)
	if err == nil {
		resident.ResolvePending(requestID, WorkerReply{Typed: payload})
	}
}

func decodeTypedDaemonResponse(reply WorkerReply) (DaemonResponse, error) {
	payload, err := reply.TypedResponse()
	if err != nil {
		return DaemonResponse{}, err
	}
	var response DaemonResponse
	if err := json.Unmarshal(payload, &response); err != nil {
		return DaemonResponse{}, err
	}
	return response, nil
}

func (s *Supervisor) routeCommandTyped(ctx context.Context, resident *ResidentWorker, commandType string, payload json.RawMessage, timeout time.Duration, admission RouteAdmission) (DaemonResponse, error) {
	reply, err := s.routeCommand(ctx, resident, commandType, payload, timeout, admission)
	if err != nil {
		return DaemonResponse{}, err
	}
	return decodeTypedDaemonResponse(reply)
}
func (s *Supervisor) routeCommandReadyTyped(ctx context.Context, resident *ResidentWorker, commandType string, payload json.RawMessage, timeout time.Duration, admission RouteAdmission) (DaemonResponse, error) {
	reply, err := s.RouteCommandReady(ctx, resident, commandType, payload, timeout, admission)
	if err != nil {
		return DaemonResponse{}, err
	}
	return decodeTypedDaemonResponse(reply)
}

func (s *Supervisor) routeCommandOnTyped(ctx context.Context, resident *ResidentWorker, commandChannel chan WorkerRequest, commandType string, payload json.RawMessage, timeout time.Duration, admission RouteAdmission) (DaemonResponse, error) {
	reply, err := s.routeCommandOn(ctx, resident, commandChannel, commandType, payload, timeout, admission)
	if err != nil {
		return DaemonResponse{}, err
	}
	return decodeTypedDaemonResponse(reply)
}

// tombstoneSavedRLMChild persists the delete boundary before archive, usage capture and
// artifact cleanup. A retry after an earlier tombstone performs finalization without writing a
// second delete record, but refuses while a matching worker process remains alive.
func (s *Supervisor) tombstoneSavedRLMChild(ctx context.Context, selector string, childID *string, reason RlmLedgerDeleteReason) error {
	ledger, err := s.rlmSpawnLedgerFor(nil)
	if err != nil {
		return fmt.Errorf("resolve the spawn ledger sessions dir: %w", err)
	}
	edges, err := ledger.LiveEdges()
	if err != nil {
		return fmt.Errorf("read the spawn ledger edges: %w", err)
	}
	resolvedID, sessionFile, ok := resolveLedgerChild(edges, selector, childID)
	if ok {
		if err := ledger.AppendDelete(resolvedID, sessionFile, reason); err != nil {
			return fmt.Errorf("tombstone RLM subagent %s: %w", resolvedID, err)
		}
	} else {
		deleted, err := ledger.Edges(true)
		if err != nil {
			return fmt.Errorf("read the spawn ledger edges: %w", err)
		}
		deletedEdges := make([]RlmLedgerEdge, 0, len(deleted))
		for _, edge := range deleted {
			if edge.Deleted != nil {
				deletedEdges = append(deletedEdges, edge)
			}
		}
		resolvedID, sessionFile, ok = resolveLedgerChild(deletedEdges, selector, childID)
		if !ok {
			return fmt.Errorf("stopped RLM subagent %q is not in the spawn ledger", selector)
		}
		canonical := CanonicalSessionPath(sessionFile)
		for _, descriptor := range LoadDescriptors(s.descriptorDir, s.options.SocketPath) {
			sameSession := descriptor.SessionFile != "" && CanonicalSessionPath(descriptor.SessionFile) == canonical
			if sameSession && !WorkerProcessGone(ctx, descriptor.PID, descriptor.ProcessStartID) {
				return fmt.Errorf("deleted RLM subagent %q: worker %s (pid %d) is still running; delete refused until it exits", selector, descriptor.WorkerID, descriptor.PID)
			}
		}
	}
	live := s.liveSessionFiles(ctx)
	if s.registry.FindBySessionFile(sessionFile) != nil {
		return nil
	}
	if err := FinalizeArchivedStop(ledger, sessionFile, live); err != nil {
		return err
	}
	s.captureDeletedChildUsage(ctx, sessionFile, resolvedID, "rlm_delete")
	RemoveSessionArtifacts(sessionFile)
	changed := s.refreshDeletedDescendantUsage(ctx)
	canonical := CanonicalSessionPath(sessionFile)
	var removed []string
	s.rosterMu.Lock()
	if row := s.roster.BySessionFile(canonical); row != nil {
		removed = append(removed, row.AgentID)
		s.roster.Delete(row.AgentID)
	}
	s.rosterMu.Unlock()
	s.pushRosterUpdate(changed, removed)
	return nil
}
