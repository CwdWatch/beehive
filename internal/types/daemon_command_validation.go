package types

import (
	"bytes"
	"encoding/json"
	"fmt"
)

func validateDaemonCommandFieldTypes(raw json.RawMessage, commandType string) error {
	return validateDaemonTaggedFieldTypes(raw, "command", commandType, daemonCommandFieldKinds[commandType])
}

func validateDaemonTaggedFieldTypes(raw json.RawMessage, label, variant string, fields []daemonCommandFieldSchema) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return err
	}
	for _, schema := range fields {
		field, kind := schema.name, schema.kind
		value, ok := object[field]
		if !ok {
			continue
		}
		optional := len(kind) > 0 && kind[0] == '?'
		if optional {
			kind = kind[1:]
		}
		value = bytes.TrimSpace(value)
		if bytes.Equal(value, []byte("null")) {
			if optional || kind == "any" {
				continue
			}
			return fmt.Errorf("%s %s field %s cannot be null", label, variant, field)
		}
		if err := validateDaemonCommandFieldValue(value, kind); err != nil {
			return fmt.Errorf("%s %s field %s: %w", label, variant, field, err)
		}
	}
	return nil
}

func validateDaemonCommandFieldValue(raw json.RawMessage, kind string) error {
	switch kind {
	case "string":
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fmt.Errorf("expected string")
		}
		var value string
		return json.Unmarshal(raw, &value)
	case "bool":
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fmt.Errorf("expected boolean")
		}
		var value bool
		return json.Unmarshal(raw, &value)
	case "uint32":
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fmt.Errorf("expected unsigned integer")
		}
		var value uint32
		return json.Unmarshal(raw, &value)
	case "uint64":
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fmt.Errorf("expected unsigned integer")
		}
		var value uint64
		return json.Unmarshal(raw, &value)
	case "int64":
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fmt.Errorf("expected integer")
		}
		var value int64
		return json.Unmarshal(raw, &value)
	case "float64":
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fmt.Errorf("expected number")
		}
		var value float64
		return json.Unmarshal(raw, &value)
	case "any":
		return nil
	case "map[string]string":
		var value map[string]json.RawMessage
		if err := json.Unmarshal(raw, &value); err != nil {
			return err
		}
		if value == nil {
			return fmt.Errorf("expected object")
		}
		for key, item := range value {
			if err := validateDaemonCommandFieldValue(item, "string"); err != nil {
				return fmt.Errorf("map value %q: %w", key, err)
			}
		}
		return nil
	case "[]string":
		var values []json.RawMessage
		if err := json.Unmarshal(raw, &values); err != nil {
			return err
		}
		for index, item := range values {
			if err := validateDaemonCommandFieldValue(item, "string"); err != nil {
				return fmt.Errorf("element %d: %w", index, err)
			}
		}
		return nil
	case "[]any":
		var value []json.RawMessage
		return json.Unmarshal(raw, &value)
	case "[]AgentMessage":
		var values []json.RawMessage
		if err := json.Unmarshal(raw, &values); err != nil {
			return err
		}
		for index, item := range values {
			var message AgentMessage
			if err := json.Unmarshal(item, &message); err != nil {
				return fmt.Errorf("element %d: %w", index, err)
			}
		}
		return nil
	case "object:DaemonResumeCursor":
		var value DaemonResumeCursor
		return json.Unmarshal(raw, &value)
	case "object:DaemonErrorInfo":
		return validateDaemonObject[DaemonErrorInfo](raw)
	case "object:DaemonSavedSessionInfo":
		return validateDaemonObject[DaemonSavedSessionInfo](raw)
	case "object:DaemonProtocolInfo":
		return validateDaemonObject[DaemonProtocolInfo](raw)
	case "object:DaemonRuntimeIdentity":
		return validateDaemonObject[DaemonRuntimeIdentity](raw)
	case "object:DaemonEventMeta":
		return validateDaemonObject[DaemonEventMeta](raw)
	case "object:DaemonSessionSnapshot":
		return validateDaemonObject[DaemonSessionSnapshot](raw)
	case "object:DaemonReplayInfo":
		return validateDaemonObject[DaemonReplayInfo](raw)
	case "object:DaemonEventCursor":
		return validateDaemonObject[DaemonEventCursor](raw)
	case "enum:StreamingBehavior":
		var value StreamingBehavior
		return json.Unmarshal(raw, &value)
	case "enum:DaemonClosingReason":
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return err
		}
		if DaemonClosingReason(value) != DaemonClosingReasonShutdown {
			return fmt.Errorf("unknown daemon closing reason %q", value)
		}
		return nil
	case "enum:DaemonSessionClosedReason":
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return err
		}
		switch DaemonSessionClosedReason(value) {
		case DaemonSessionClosedReasonKilled, DaemonSessionClosedReasonShutdown, DaemonSessionClosedReasonCompleted, DaemonSessionClosedReasonReplaced:
			return nil
		default:
			return fmt.Errorf("unknown daemon session closed reason %q", value)
		}
	case "enum:SnapshotPurpose":
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return err
		}
		switch SnapshotPurpose(value) {
		case SnapshotPurposeAttach, SnapshotPurposeReplacement, SnapshotPurposeCatchup:
			return nil
		default:
			return fmt.Errorf("unknown snapshot purpose %q", value)
		}
	case "object:DaemonWorkerPeerGrant":
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return err
		}
		for _, field := range []string{"grantId", "token", "expiresAt", "purpose", "workerInstanceId", "activeSessionId", "issuerGeneration"} {
			value, ok := fields[field]
			if !ok {
				return fmt.Errorf("missing required field %s", field)
			}
			if err := validateDaemonCommandFieldValue(value, "string"); err != nil {
				return fmt.Errorf("field %s: %w", field, err)
			}
		}
		var value DaemonWorkerPeerGrant
		return json.Unmarshal(raw, &value)
	case "object:TranscriptPage":
		var value TranscriptPage
		return json.Unmarshal(raw, &value)
	case "object:PromptSegmentEdit":
		var value PromptSegmentEdit
		return json.Unmarshal(raw, &value)
	case "enum:CycleDirection":
		var value CycleDirection
		return json.Unmarshal(raw, &value)
	case "enum:DaemonSessionLifecycle":
		var value DaemonSessionLifecycle
		return json.Unmarshal(raw, &value)
	case "enum:ForkPosition":
		var value ForkPosition
		return json.Unmarshal(raw, &value)
	case "enum:ServiceTier":
		var value ServiceTier
		return json.Unmarshal(raw, &value)
	case "enum:Transport":
		var value Transport
		return json.Unmarshal(raw, &value)
	default:
		return fmt.Errorf("unhandled wire field kind %q", kind)
	}
}

func validateDaemonObject[T any](raw json.RawMessage) error {
	var value T
	return json.Unmarshal(raw, &value)
}
