package daemon

import (
	"encoding/json"
	"fmt"

	"github.com/csmoke66/beehive/internal/types"
)

// ClientCommandPayload adds connection identity and flattens create config for the worker.
// OrderedObject keeps serde-compatible field order while retaining unknown command fields.
func ClientCommandPayload(command json.RawMessage, clientID string) (string, json.RawMessage, error) {
	var envelope types.OrderedObject
	if err := json.Unmarshal(command, &envelope); err != nil {
		return "", nil, fmt.Errorf("decode daemon command: %w", err)
	}
	payload := envelope
	if nested, ok := envelope.Values["command"]; ok {
		if err := json.Unmarshal(nested, &payload); err != nil {
			return "", nil, fmt.Errorf("decode nested daemon command: %w", err)
		}
	}
	kind := ClientCommandType(command)
	if kind == "" {
		_ = json.Unmarshal(payload.Values["type"], &kind)
	}
	client, _ := json.Marshal(clientID)
	payload.Set("clientId", client)
	if config, ok := payload.Values["config"]; ok {
		var fields types.OrderedObject
		if err := json.Unmarshal(config, &fields); err == nil {
			for _, key := range fields.Keys {
				payload.Set(key, fields.Values[key])
			}
		}
		delete(payload.Values, "config")
	}
	result, err := json.Marshal(payload)
	if err != nil {
		return "", nil, fmt.Errorf("encode worker command: %w", err)
	}
	return kind, result, nil
}

// ClientCommandDomain identifies the first supervisor routing stage that owns a command.
// Commands not handled by a supervisor-side catalog or lifecycle arm fall through to
// schedule routing, whose final arm forwards the command to its addressed worker.
func ClientCommandDomain(command json.RawMessage) string {
	kind := ClientCommandType(command)
	switch {
	case isDaemonCommand(kind):
		return "daemon"
	case isTransportCommand(kind):
		return "transport"
	case isSavedSessionCommand(kind):
		return "saved-session"
	case isLiveSessionCommand(kind):
		return "live-session"
	case isAttachCommand(kind):
		return "attach"
	case isScheduleCommand(kind):
		return "schedule"
	default:
		return "worker-route"
	}
}
