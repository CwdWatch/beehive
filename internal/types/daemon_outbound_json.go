package types

import (
	"bytes"
	"encoding/json"
	"fmt"
)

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
	known := map[string]bool{"path": true, "id": true, "cwd": true, "name": true, "state": true, "parentSessionPath": true, "rlmDepth": true, "created": true, "modified": true, "messageCount": true, "firstMessage": true, "usage": true, "model": true}
	decoded.Rest = NewOrderedObject()
	for _, key := range fields.Keys {
		if !known[key] {
			decoded.Rest.Set(key, fields.Values[key])
		}
	}
	*v = DaemonSavedSessionInfo(decoded)
	return nil
}
func (v DaemonSavedSessionInfo) MarshalJSON() ([]byte, error) {
	type alias DaemonSavedSessionInfo
	raw, err := json.Marshal(alias(v))
	if err != nil {
		return nil, err
	}
	var fields OrderedObject
	if err = json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	known := map[string]bool{"path": true, "id": true, "cwd": true, "name": true, "state": true, "parentSessionPath": true, "rlmDepth": true, "created": true, "modified": true, "messageCount": true, "firstMessage": true, "usage": true, "model": true}
	for _, key := range v.Rest.Keys {
		if !known[key] {
			if value, ok := v.Rest.Values[key]; ok {
				fields.Set(key, value)
			}
		}
	}
	return json.Marshal(fields)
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
	known := map[string]bool{"activeSessionId": true, "summary": true, "state": true, "messages": true, "sessionContext": true, "sessionTree": true, "lastEventSequence": true, "lastEventCursor": true, "parent": true, "children": true}
	decoded.Rest = NewOrderedObject()
	for _, key := range fields.Keys {
		if !known[key] {
			decoded.Rest.Set(key, fields.Values[key])
		}
	}
	*v = DaemonSessionSnapshot(decoded)
	return nil
}
func (v DaemonSessionSnapshot) MarshalJSON() ([]byte, error) {
	type alias DaemonSessionSnapshot
	raw, err := json.Marshal(alias(v))
	if err != nil {
		return nil, err
	}
	var fields OrderedObject
	if err = json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	known := map[string]bool{"activeSessionId": true, "summary": true, "state": true, "messages": true, "sessionContext": true, "sessionTree": true, "lastEventSequence": true, "lastEventCursor": true, "parent": true, "children": true}
	for _, key := range v.Rest.Keys {
		if !known[key] {
			if value, ok := v.Rest.Values[key]; ok {
				fields.Set(key, value)
			}
		}
	}
	return json.Marshal(fields)
}
