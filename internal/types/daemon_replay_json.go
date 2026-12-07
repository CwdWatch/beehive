package types

import (
	"encoding/json"
	"fmt"
)

func (v *DaemonReplayInfo) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if fields == nil {
		return fmt.Errorf("expected replay info object")
	}
	for _, key := range []string{"status", "toSequence"} {
		if _, ok := fields[key]; !ok {
			return fmt.Errorf("replay info missing %s", key)
		}
	}
	schema := []daemonCommandFieldSchema{{"status", "string"}, {"toSequence", "uint64"}, {"fromSequence", "?uint64"}, {"fromCursor", "?object:DaemonEventCursor"}, {"toCursor", "?object:DaemonEventCursor"}, {"reason", "?string"}}
	if err := validateDaemonTaggedFieldTypes(raw, "replay", "info", schema); err != nil {
		return err
	}
	for key := range fields {
		switch key {
		case "status", "toSequence", "fromSequence", "fromCursor", "toCursor", "reason":
		default:
			delete(fields, key)
		}
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	type alias DaemonReplayInfo
	var decoded alias
	if err := json.Unmarshal(filtered, &decoded); err != nil {
		return err
	}
	switch decoded.Status {
	case DaemonReplayStatusComplete, DaemonReplayStatusPartial, DaemonReplayStatusUnavailable:
	default:
		return fmt.Errorf("unknown replay status %q", decoded.Status)
	}
	*v = DaemonReplayInfo(decoded)
	return nil
}

func (v *DaemonResumeCursor) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if fields == nil {
		return fmt.Errorf("expected resume cursor object")
	}
	for key := range fields {
		switch key {
		case "activeSessionId", "generation", "sequence", "eventSequence":
		default:
			delete(fields, key)
		}
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	type alias DaemonResumeCursor
	var decoded alias
	if err := json.Unmarshal(filtered, &decoded); err != nil {
		return err
	}
	*v = DaemonResumeCursor(decoded)
	return nil
}

func (v *DaemonEventCursor) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if fields == nil {
		return fmt.Errorf("expected event cursor object")
	}
	for _, key := range []string{"generation", "sequence"} {
		if _, ok := fields[key]; !ok {
			return fmt.Errorf("event cursor missing %s", key)
		}
	}
	schema := []daemonCommandFieldSchema{{"generation", "string"}, {"sequence", "uint64"}}
	if err := validateDaemonTaggedFieldTypes(raw, "event", "cursor", schema); err != nil {
		return err
	}
	for key := range fields {
		switch key {
		case "generation", "sequence":
		default:
			delete(fields, key)
		}
	}
	filtered, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	type alias DaemonEventCursor
	var decoded alias
	if err := json.Unmarshal(filtered, &decoded); err != nil {
		return err
	}
	*v = DaemonEventCursor(decoded)
	return nil
}
