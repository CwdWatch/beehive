package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
)

// isDaemonCommand reports whether this command belongs to this routing stage.
func isDaemonCommand(commandType string) bool {
	switch commandType {
	case "ack_result", "restart", "shutdown", "roster_subscribe", "roster_unsubscribe", "worker_idle_passivation", "worker_roster_delta", "worker_register":
		return true
	default:
		return false
	}
}

// ShutdownLogFields sanitizes request-controlled IDs before writing attribution to logs.
func ShutdownLogFields(clientID, commandID string) (string, string) {
	clean := func(value string) string { return strings.NewReplacer("\n", " ", "\r", " ").Replace(value) }
	return clean(clientID), clean(commandID)
}

// DaemonCommandHandledLocally identifies commands consumed by the supervisor rather
// than forwarded to a session worker.
func DaemonCommandHandledLocally(commandType string) bool {
	switch commandType {
	case "ack_result", "shutdown", "restart", "roster_subscribe", "roster_unsubscribe",
		"worker_idle_passivation", "worker_register", "worker_event", "worker_request", "worker_response":
		return true
	default:
		return false
	}
}

func (s *Supervisor) executeDaemonClientCommand(request clientCommandContext) (ClientDispatchResult, bool) {
	envelope := request.envelope
	switch envelope.Type {
	case "ack_result":
		return ClientDispatchResult{}, true
	case "restart", "shutdown":
		clientID, commandID := ShutdownLogFields(request.clientID, envelope.ID)
		s.logLine(fmt.Sprintf("%s requested by client %s (command %s)", envelope.Type, clientID, commandID))
		if !s.shuttingDown.Swap(true) {
			s.clientEventHub().broadcast(DaemonClosingShutdownEvent(), request.connection.id)
		}
		return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(envelope.ID, envelope.Type, true, nil, ""), DaemonClosingShutdownEvent()}, Stop: true}, true
	case "roster_subscribe":
		request.connection.rosterMu.Lock()
		request.connection.roster = true
		request.connection.rosterMu.Unlock()
		return ClientDispatchResult{Frames: [][]byte{marshalDaemonResponse(s.HandleRosterSubscribe(envelope.ID, envelope.Type))}}, true
	case "roster_unsubscribe":
		request.connection.rosterMu.Lock()
		request.connection.roster = false
		request.connection.rosterMu.Unlock()
		return ClientDispatchResult{Frames: [][]byte{marshalDaemonResponse(s.HandleRosterUnsubscribe(envelope.ID, envelope.Type))}}, true
	case "worker_idle_passivation":
		var input struct {
			WorkerToken string  `json:"workerToken"`
			IdleMinutes *uint64 `json:"idleMinutes"`
		}
		if err := json.Unmarshal(envelope.Command, &input); err != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, err.Error())}}, true
		}
		if _, err := HandleWorkerIdlePassivation(request.ctx, s, input.WorkerToken, input.IdleMinutes); err != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, err.Error())}}, true
		}
		return ClientDispatchResult{Frames: [][]byte{marshalClientResponse(envelope.ID, envelope.Type, true, nil, "")}}, true
	case "worker_register":
		var input struct {
			ActiveSessionID  string  `json:"activeSessionId"`
			SessionID        *string `json:"sessionId"`
			SocketPath       string  `json:"socketPath"`
			WorkerInstanceID *string `json:"workerInstanceId"`
			PID              int     `json:"pid"`
			WorkerToken      string  `json:"workerToken"`
		}
		if err := json.Unmarshal(envelope.Command, &input); err != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, err.Error())}}, true
		}
		registration := WorkerRegistration{ActiveSessionID: input.ActiveSessionID, SessionID: input.SessionID, SocketPath: input.SocketPath, WorkerInstanceID: input.WorkerInstanceID, PID: input.PID}
		response := s.HandleWorkerRegister(request.ctx, envelope.ID, envelope.Type, registration, input.WorkerToken)
		return ClientDispatchResult{Frames: [][]byte{marshalDaemonResponse(response)}}, true
	case "worker_roster_delta":
		var delta WorkerRosterDelta
		if err := json.Unmarshal(envelope.Command, &delta); err != nil {
			return ClientDispatchResult{Frames: [][]byte{marshalClientFailure(envelope.ID, envelope.Type, err.Error())}}, true
		}
		response := s.HandleWorkerRosterDelta(request.ctx, envelope.ID, envelope.Type, delta)
		return ClientDispatchResult{Frames: [][]byte{marshalDaemonResponse(response)}}, true
	default:
		return ClientDispatchResult{}, false
	}
}
