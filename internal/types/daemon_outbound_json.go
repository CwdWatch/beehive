package types

import (
	"bytes"
	"encoding/json"
	"fmt"
)

var savedSessionInfoFields = map[string]bool{"path": true, "id": true, "cwd": true, "name": true, "state": true, "parentSessionPath": true, "rlmDepth": true, "created": true, "modified": true, "messageCount": true, "firstMessage": true, "usage": true, "model": true}
var sessionSnapshotFields = map[string]bool{"activeSessionId": true, "summary": true, "state": true, "messages": true, "sessionContext": true, "sessionTree": true, "lastEventSequence": true, "lastEventCursor": true, "parent": true, "children": true}

func outboundRest(fields OrderedObject, known map[string]bool) OrderedObject {
	rest := NewOrderedObject()
	for _, key := range fields.Keys {
		if !known[key] {
			rest.Set(key, fields.Values[key])
		}
	}
	return rest
}

func marshalOutboundWithRest(value any, rest OrderedObject, known map[string]bool) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var fields OrderedObject
	if err = json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	for _, key := range rest.Keys {
		if !known[key] {
			if value, ok := rest.Values[key]; ok {
				fields.Set(key, value)
			}
		}
	}
	return json.Marshal(fields)
}

func requiredOutboundFields(fields OrderedObject, names ...string) error {
	for _, name := range names {
		value, ok := fields.Values[name]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return fmt.Errorf("missing required daemon outbound field %s", name)
		}
	}
	return nil
}

func (v *DaemonSavedSessionInfo) UnmarshalJSON(raw []byte) error {
	var fields OrderedObject
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if err := requiredOutboundFields(fields, "path", "id", "cwd", "created", "modified", "messageCount", "firstMessage"); err != nil {
		return err
	}
	type alias DaemonSavedSessionInfo
	encoded, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	var decoded alias
	if err = json.Unmarshal(encoded, &decoded); err != nil {
		return err
	}
	for _, value := range []*json.RawMessage{&decoded.State, &decoded.Usage, &decoded.Model} {
		if string(*value) == "null" {
			*value = nil
		}
	}
	decoded.Rest = outboundRest(fields, savedSessionInfoFields)
	*v = DaemonSavedSessionInfo(decoded)
	return nil
}
func (v DaemonSavedSessionInfo) MarshalJSON() ([]byte, error) {
	type alias DaemonSavedSessionInfo
	return marshalOutboundWithRest(alias(v), v.Rest, savedSessionInfoFields)
}
func (v *DaemonSessionSnapshot) UnmarshalJSON(raw []byte) error {
	var fields OrderedObject
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if err := requiredOutboundFields(fields, "activeSessionId", "messages", "lastEventSequence"); err != nil {
		return err
	}
	for _, name := range []string{"summary", "state"} {
		if _, ok := fields.Values[name]; !ok {
			return fmt.Errorf("missing required daemon outbound field %s", name)
		}
	}
	type alias DaemonSessionSnapshot
	encoded, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	var decoded alias
	if err = json.Unmarshal(encoded, &decoded); err != nil {
		return err
	}
	for _, value := range []*json.RawMessage{&decoded.SessionContext, &decoded.SessionTree, &decoded.Parent, &decoded.Children} {
		if string(*value) == "null" {
			*value = nil
		}
	}
	decoded.Rest = outboundRest(fields, sessionSnapshotFields)
	*v = DaemonSessionSnapshot(decoded)
	return nil
}
func (v DaemonSessionSnapshot) MarshalJSON() ([]byte, error) {
	type alias DaemonSessionSnapshot
	return marshalOutboundWithRest(alias(v), v.Rest, sessionSnapshotFields)
}
