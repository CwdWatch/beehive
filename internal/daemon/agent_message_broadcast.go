package daemon

import "sort"

// BroadcastResident is the narrow worker contract used by selector-less
// agent-message controls.
type BroadcastResident interface {
	LiveConnected() bool
	CreatedAt() string
	Forward(command any, clientID string) Response
}

// Response is a daemon response projected onto the broadcast surface.
type Response struct {
	ID      string `json:"id,omitempty"`
	Success bool   `json:"success"`
	Data    any    `json:"data,omitempty"`
	Error   string `json:"error,omitempty"`
}

// LiveWorkersInCreationOrder filters and orders residents deterministically.
func LiveWorkersInCreationOrder(residents []BroadcastResident) []BroadcastResident {
	out := make([]BroadcastResident, 0, len(residents))
	for _, r := range residents {
		if r.LiveConnected() {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt() < out[j].CreatedAt() })
	return out
}

// AgentMessagesStatusBroadcast returns the first worker status or the canonical empty status.
func AgentMessagesStatusBroadcast(residents []BroadcastResident, command any, clientID, commandID string) Response {
	for _, r := range LiveWorkersInCreationOrder(residents) {
		response := r.Forward(command, clientID)
		response.ID = commandID
		return response
	}
	return Response{ID: commandID, Success: true, Data: map[string]any{"paused": false, "limits": map[string]any{}}}
}

// AgentMessagesPauseResumeBroadcast sends to every eligible resident, preferring
// the first failure; otherwise it returns the first success data.
func AgentMessagesPauseResumeBroadcast(residents []BroadcastResident, command any, clientID, commandID string) Response {
	var firstFailure *Response
	var firstData any
	hasData := false
	for _, r := range LiveWorkersInCreationOrder(residents) {
		response := r.Forward(command, clientID)
		response.ID = commandID
		if !response.Success {
			if firstFailure == nil {
				copy := response
				firstFailure = &copy
			}
			continue
		}
		if !hasData {
			firstData = response.Data
			hasData = true
		}
	}
	if firstFailure != nil {
		return *firstFailure
	}
	return Response{ID: commandID, Success: true, Data: firstData}
}
