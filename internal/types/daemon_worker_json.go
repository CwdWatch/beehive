package types

import (
	"bytes"
	"encoding/json"
	"fmt"
)

func decodeFlattened(raw []byte, dst any, known ...string) (map[string]json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, fmt.Errorf("expected JSON object")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return nil, err
	}
	for _, key := range known {
		delete(obj, key)
	}
	return obj, nil
}

// Worker records use exact serde field names; encoding/json otherwise matches names case-insensitively.
func decodeWorkerFlattened(raw []byte, dst any, known ...string) (map[string]json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, fmt.Errorf("expected JSON object")
	}
	fields := make(map[string]json.RawMessage)
	for _, key := range known {
		if value, ok := obj[key]; ok {
			fields[key] = value
			delete(obj, key)
		}
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(encoded, dst); err != nil {
		return nil, err
	}
	return obj, nil
}
func marshalFlattened(value any, rest map[string]json.RawMessage) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	for key, value := range rest {
		if _, exists := fields[key]; !exists {
			fields[key] = value
		}
	}
	return json.Marshal(fields)
}
func requireWorkerFields(obj map[string]json.RawMessage, fields ...string) error {
	for _, field := range fields {
		value, ok := obj[field]
		if !ok || string(bytes.TrimSpace(value)) == "null" {
			return fmt.Errorf("missing required field %s", field)
		}
	}
	return nil
}

func (v *DaemonResponse) UnmarshalJSON(raw []byte) error {
	type alias DaemonResponse
	var decoded alias
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	if bytes.Equal(bytes.TrimSpace(decoded.Data), []byte("null")) {
		decoded.Data = nil
	}
	*v = DaemonResponse(decoded)
	return nil
}

func (v *DaemonWorkerPeerGrant) UnmarshalJSON(raw []byte) error {
	type alias DaemonWorkerPeerGrant
	var decoded alias
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return err
	}
	if obj == nil {
		return fmt.Errorf("expected peer grant object")
	}
	if err := requireWorkerFields(obj, "grantId", "token", "expiresAt", "purpose", "workerInstanceId", "activeSessionId", "issuerGeneration"); err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	*v = DaemonWorkerPeerGrant(decoded)
	return nil
}
func (v DaemonWorkerPeerGrant) MarshalJSON() ([]byte, error) {
	type alias DaemonWorkerPeerGrant
	return json.Marshal(alias(v))
}

func (v *DurableDaemonCreateCommand) UnmarshalJSON(raw []byte) error {
	type alias DurableDaemonCreateCommand
	var decoded alias
	rest, err := decodeWorkerFlattened(raw, &decoded, "sessionPath", "noSession")
	if err != nil {
		return err
	}
	*v = DurableDaemonCreateCommand(decoded)
	v.Rest = rest
	return nil
}
func (v DurableDaemonCreateCommand) MarshalJSON() ([]byte, error) {
	type alias DurableDaemonCreateCommand
	return marshalFlattened(alias(v), v.Rest)
}

func (v *DaemonWorkerDescriptor) UnmarshalJSON(raw []byte) error {
	type alias DaemonWorkerDescriptor
	var decoded alias
	known := []string{"version", "workerId", "pid", "processStartId", "socketPath", "recoveryJournalPath", "orphanProcessJournalPath", "supervisorSocketPath", "authenticationToken", "workerInstanceId", "rootActiveSessionId", "ownerClientId", "rootSessionId", "sessionFile", "sessionDir", "telemetryDisabled", "createdAt", "updatedAt", "lifecycle", "createCommand", "consecutiveFailures", "stopRequestedAt", "archiveOnStop", "lastFailureAt", "lastError"}
	rest, err := decodeWorkerFlattened(raw, &decoded, known...)
	if err != nil {
		return err
	}
	var obj map[string]json.RawMessage
	if err = json.Unmarshal(raw, &obj); err != nil {
		return err
	}
	for _, key := range []string{"version", "workerId", "pid", "socketPath", "recoveryJournalPath", "supervisorSocketPath", "authenticationToken", "rootActiveSessionId", "createdAt", "updatedAt", "lifecycle", "createCommand", "consecutiveFailures"} {
		if err = requireWorkerFields(obj, key); err != nil {
			return err
		}
	}
	switch decoded.Lifecycle {
	case DaemonWorkerLifecycleStarting, DaemonWorkerLifecycleReady, DaemonWorkerLifecycleRecovering, DaemonWorkerLifecycleFailed:
	default:
		return fmt.Errorf("unknown worker lifecycle %q", decoded.Lifecycle)
	}
	*v = DaemonWorkerDescriptor(decoded)
	v.Rest = rest
	return nil
}
func (v DaemonWorkerDescriptor) MarshalJSON() ([]byte, error) {
	type alias DaemonWorkerDescriptor
	return marshalFlattened(alias(v), v.Rest)
}
