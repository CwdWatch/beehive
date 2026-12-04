package daemon

import (
	"encoding/json"
	"fmt"
)

// ClientCommandPayload adds connection identity and flattens create config for the worker.
func ClientCommandPayload(command json.RawMessage, clientID string) (string, json.RawMessage, error) {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(command, &payload); err != nil {
		return "", nil, fmt.Errorf("decode daemon command: %w", err)
	}
	kind := ClientCommandType(command)
	if nested, ok := payload["command"]; ok {
		_ = json.Unmarshal(nested, &payload)
	}
	if kind == "" {
		_ = json.Unmarshal(payload["type"], &kind)
	}
	client, _ := json.Marshal(clientID)
	payload["clientId"] = client
	if config, ok := payload["config"]; ok {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(config, &fields); err == nil {
			for key, value := range fields {
				payload[key] = value
			}
		}
		delete(payload, "config")
	}
	result, err := json.Marshal(payload)
	if err != nil {
		return "", nil, fmt.Errorf("encode worker command: %w", err)
	}
	return kind, result, nil
}
