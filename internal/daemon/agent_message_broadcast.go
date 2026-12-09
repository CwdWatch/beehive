package daemon

import (
	"context"
	"encoding/json"
	"sort"
	"time"
)

// isStopping combines supervisor shutdown and resident stop admission state.
func (s *Supervisor) isStopping(resident *ResidentWorker) bool {
	return s.shuttingDown.Load() || resident.RouteState().StopRequested()
}

// IsLiveConnectedWorker matches the Rust live-worker predicate, excluding shutdown workers.
func (s *Supervisor) IsLiveConnectedWorker(resident *ResidentWorker) bool {
	if resident == nil || s.isStopping(resident) {
		return false
	}
	state := resident.RouteState()
	return !state.Retired() && resident.DescriptorSnapshot().Lifecycle == "ready" && state.Connected
}

// LiveWorkersInCreationOrder returns connected workers in stable creation order.
func (s *Supervisor) LiveWorkersInCreationOrder() []*ResidentWorker {
	rows := make([]*ResidentWorker, 0)
	created := make(map[*ResidentWorker]string)
	for _, resident := range s.registry.List() {
		if s.IsLiveConnectedWorker(resident) {
			rows = append(rows, resident)
			created[resident] = resident.DescriptorSnapshot().CreatedAt
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return created[rows[i]] < created[rows[j]] })
	return rows
}

func (s *Supervisor) forwardAgentMessageCommand(ctx context.Context, resident *ResidentWorker, command json.RawMessage, clientID string) DaemonResponse {
	commandType, payload, err := ClientCommandPayload(command, clientID)
	if err != nil {
		msg := err.Error()
		return DaemonResponse{Type: ClientCommandType(command), Success: false, Error: &msg}
	}
	response, err := s.routeCommandTyped(ctx, resident, commandType, payload, time.Duration(RouteTimeout())*time.Millisecond, ClientRequest)
	if err != nil {
		msg := err.Error()
		return DaemonResponse{Type: commandType, Success: false, Error: &msg}
	}
	return response
}
func responseWireLine(response DaemonResponse) json.RawMessage {
	encoded, err := json.Marshal(response)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return encoded
}

// HandleAgentMessagesStatusBroadcast forwards to the first live worker; no live worker yields
// the protocol's successful empty-status response.
func (s *Supervisor) HandleAgentMessagesStatusBroadcast(ctx context.Context, command json.RawMessage, clientID, commandID string) ([]json.RawMessage, bool) {
	workers := s.LiveWorkersInCreationOrder()
	if len(workers) > 0 {
		response := s.forwardAgentMessageCommand(ctx, workers[0], command, clientID)
		response.ID = &commandID
		return []json.RawMessage{responseWireLine(response)}, false
	}
	response := DaemonResponse{Type: ClientCommandType(command), ID: &commandID, Success: true, Data: map[string]any{"paused": false, "limits": map[string]any{}}}
	return []json.RawMessage{responseWireLine(response)}, false
}

// HandleAgentMessagesPauseResumeBroadcast sends the command to every live worker. It returns
// the first failure, otherwise the first success's data (including explicit null when none).
func (s *Supervisor) HandleAgentMessagesPauseResumeBroadcast(ctx context.Context, command json.RawMessage, clientID, commandID string) ([]json.RawMessage, bool) {
	workers := s.LiveWorkersInCreationOrder()
	var firstFailure *DaemonResponse
	var firstData any
	hasData := false
	for _, worker := range workers {
		response := s.forwardAgentMessageCommand(ctx, worker, command, clientID)
		response.ID = &commandID
		if !response.Success && firstFailure == nil {
			copy := response
			firstFailure = &copy
			continue
		}
		if response.Success && !hasData {
			firstData = response.Data
			hasData = true
		}
	}
	if firstFailure != nil {
		return []json.RawMessage{responseWireLine(*firstFailure)}, false
	}
	response := DaemonResponse{Type: ClientCommandType(command), ID: &commandID, Success: true, Data: firstData}
	return []json.RawMessage{responseWireLine(response)}, false
}
