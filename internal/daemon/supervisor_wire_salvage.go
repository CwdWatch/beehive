package daemon

import (
	"encoding/json"
	"errors"
)

// SalvageID extracts a string request id from a valid JSON command line.
func SalvageID(line string) *string {
	var value map[string]json.RawMessage
	if json.Unmarshal([]byte(line), &value) != nil {
		return nil
	}
	var id string
	if json.Unmarshal(value["id"], &id) != nil {
		return nil
	}
	return &id
}

// SalvageCommandType extracts the command type from a bare command or envelope.
func SalvageCommandType(line string) *string {
	var value map[string]json.RawMessage
	if json.Unmarshal([]byte(line), &value) != nil {
		return nil
	}
	command := value
	if raw, ok := value["command"]; ok {
		if json.Unmarshal(raw, &command) != nil {
			return nil
		}
	}
	var commandType string
	if json.Unmarshal(command["type"], &commandType) != nil {
		return nil
	}
	return &commandType
}

// SnapshotPurpose identifies the attach snapshot variant being streamed.
type SnapshotPurpose string

// StreamedAttachResponse carries an attach response and the event lines emitted
// while its snapshot is streamed to the client.
type StreamedAttachResponse struct {
	Type    string          `json:"type"`
	ID      *string         `json:"id,omitempty"`
	Command string          `json:"command"`
	Data    json.RawMessage `json:"data,omitempty"`
	Success bool            `json:"success"`
	Error   *string         `json:"error,omitempty"`
}

// StreamedAttachLines renders the response followed by streamed event records. If
// identifying the snapshot fails, it returns a single failure response instead.
func StreamedAttachLines(response StreamedAttachResponse, activeSessionID string, purpose SnapshotPurpose, stream func(json.RawMessage, string, SnapshotPurpose) (json.RawMessage, []json.RawMessage, error)) ([][]byte, bool) {
	if response.Type == "" {
		response.Type = "response"
	}
	if len(response.Data) == 0 {
		line, _ := json.Marshal(response)
		return [][]byte{line}, false
	}
	data, events, err := stream(response.Data, activeSessionID, purpose)
	if err != nil {
		message := err.Error()
		failure := StreamedAttachResponse{ID: response.ID, Command: response.Command, Success: false, Error: &message}
		line, _ := json.Marshal(failure)
		return [][]byte{line}, false
	}
	response.Data = data
	first, _ := json.Marshal(response)
	lines := make([][]byte, 0, 1+len(events))
	lines = append(lines, first)
	for _, event := range events {
		lines = append(lines, append([]byte(nil), event...))
	}
	return lines, false
}

// supervisorAttachStreamAdapter provides the real attach-snapshot encoding path.
type supervisorAttachStreamAdapter interface {
	StreamAttachSnapshot(json.RawMessage, string, SnapshotPurpose) (json.RawMessage, []json.RawMessage, error)
}

// streamedAttachLines is the supervisor operation used by command response routing.
func (s *Supervisor) streamedAttachLines(response StreamedAttachResponse, activeSessionID string, purpose SnapshotPurpose) ([][]byte, bool) {
	adapter, ok := any(s).(supervisorAttachStreamAdapter)
	if !ok {
		return StreamedAttachLines(response, activeSessionID, purpose, func(json.RawMessage, string, SnapshotPurpose) (json.RawMessage, []json.RawMessage, error) {
			return nil, nil, errors.New("attach stream adapter is not installed")
		})
	}
	return StreamedAttachLines(response, activeSessionID, purpose, adapter.StreamAttachSnapshot)
}
