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
	if kind == "attach" || kind == "reattach" {
		var clientCapabilities []string
		if raw, ok := payload.Values["capabilities"]; ok && string(raw) != "null" {
			_ = json.Unmarshal(raw, &clientCapabilities)
		} else {
			clientCapabilities = []string{"attach_snapshot", "event_sequence"}
		}
		clientCapabilities = normalizeClientCapabilities(clientCapabilities)
		clientCapsJSON, _ := json.Marshal(clientCapabilities)
		workerCapsJSON, _ := json.Marshal([]string{"attach_snapshot", "event_sequence", "slim_attach"})
		payload.Set("capabilities", workerCapsJSON)
		payload.Set("clientCapabilities", clientCapsJSON)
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
	if kind == "delete_saved_session" && hasNoActiveSessionSelector(command) {
		return "saved-session"
	}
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

// hasNoActiveSessionSelector matches the Rust Option semantics: absent and null
// selectors are catalog operations; an empty string is a present selector.
func hasNoActiveSessionSelector(command json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(command, &fields) != nil {
		return false
	}
	if nested, ok := fields["command"]; ok {
		if json.Unmarshal(nested, &fields) != nil {
			return false
		}
	}
	selector, ok := fields["activeSessionId"]
	return !ok || string(selector) == "null"
}

// normalizeClientCapabilities mirrors the daemon protocol allowlist while preserving
// the client's capability order and duplicates.
func normalizeClientCapabilities(capabilities []string) []string {
	var normalized []string
	for _, capability := range capabilities {
		switch capability {
		case "attach_snapshot", "event_sequence", "slim_attach", "chunked_snapshot",
			"client_owned_sessions", "elide_snapshot_images", "windowed_snapshot":
			normalized = append(normalized, capability)
		}
	}
	return normalized
}
