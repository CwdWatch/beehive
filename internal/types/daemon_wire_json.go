package types

import (
	"encoding/json"
	"fmt"
)

// Command tags come from the variant schema; unknown fields remain accepted by the Rust flatten map.
var knownDaemonCommandTypes = func() map[string]bool {
	known := make(map[string]bool, len(daemonCommandFieldKinds))
	for commandType := range daemonCommandFieldKinds {
		known[commandType] = true
	}
	return known
}()
var knownDaemonOutboundTypes = map[string]bool{"daemon_closing": true, "daemon_hello": true, "heartbeats_changed": true, "response": true, "roster_update": true, "session_attached": true, "session_binding": true, "session_closed": true, "session_detached": true, "session_event": true, "session_list_item": true, "session_list_progress": true, "session_replaced": true, "session_resynced": true, "session_snapshot_begin": true, "session_snapshot_chunk": true, "session_snapshot_end": true, "session_snapshot_failed": true, "side_question_event": true}
var knownDaemonWorkerTypes = map[string]bool{"roster_delta": true, "roster_heartbeat": true}

var knownDaemonWorkerCommandTypes = map[string]bool{"worker_archive_and_shutdown": true, "worker_auth": true, "worker_cancel_update": true, "worker_commit_update": true, "worker_deliver_message": true, "worker_passivate_idle_children": true, "worker_prepare_update": true, "worker_register_peer_transport": true, "worker_subscribe": true, "worker_unsubscribe": true}

func taggedRaw(raw json.RawMessage, tag string, allowed map[string]bool) error {
	var m map[string]json.RawMessage
	if e := json.Unmarshal(raw, &m); e != nil {
		return e
	}
	if m == nil {
		return fmt.Errorf("expected tagged JSON object")
	}
	var typ string
	if e := json.Unmarshal(m[tag], &typ); e != nil {
		return fmt.Errorf("missing %s tag", tag)
	}
	if !allowed[typ] {
		return fmt.Errorf("unknown %s tag %q", tag, typ)
	}
	return nil
}
func marshalRaw(raw json.RawMessage) ([]byte, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("empty wire object")
	}
	var m json.RawMessage
	if e := json.Unmarshal(raw, &m); e != nil {
		return nil, e
	}
	return raw, nil
}
func (v *DaemonCommand) UnmarshalJSON(b []byte) error {
	typ, e := validateTaggedPresentFields(b, "type", knownDaemonCommandTypes, daemonCommandRequiredFields)
	if e != nil {
		return e
	}
	if e = validateDaemonCommandFieldTypes(b, typ); e != nil {
		return e
	}
	v.Raw = append(v.Raw[:0], b...)
	v.Type = typ
	return nil
}
func (v DaemonCommand) MarshalJSON() ([]byte, error) { return marshalRaw(v.Raw) }
func (v *DaemonCommandEnvelope) UnmarshalJSON(b []byte) error {
	var m map[string]json.RawMessage
	if e := json.Unmarshal(b, &m); e != nil {
		return e
	}
	var typ string
	_ = json.Unmarshal(m["type"], &typ)
	if typ != "command" {
		return fmt.Errorf("invalid command envelope type")
	}
	if len(m["command"]) == 0 {
		return fmt.Errorf("command envelope missing command")
	}
	if len(m["id"]) == 0 || string(m["id"]) == "null" || json.Unmarshal(m["id"], &v.ID) != nil {
		return fmt.Errorf("command envelope missing id")
	}
	var protocol map[string]json.RawMessage
	if json.Unmarshal(m["protocol"], &protocol) != nil || protocol == nil ||
		len(protocol["name"]) == 0 || string(protocol["name"]) == "null" ||
		len(protocol["version"]) == 0 || string(protocol["version"]) == "null" ||
		json.Unmarshal(m["protocol"], &v.Protocol) != nil {
		return fmt.Errorf("command envelope has invalid protocol")
	}
	v.Type = DaemonCommandFrameTypeCommand
	v.ClientID = nil
	if raw := m["clientId"]; len(raw) > 0 && string(raw) != "null" {
		var id string
		if e := json.Unmarshal(raw, &id); e != nil {
			return e
		}
		v.ClientID = &id
	}
	v.Command = new(DaemonCommand)
	if e := json.Unmarshal(m["command"], v.Command); e != nil {
		return e
	}
	v.Raw = append(v.Raw[:0], b...)
	return nil
}
func (v DaemonCommandEnvelope) MarshalJSON() ([]byte, error) {
	if len(v.Raw) > 0 {
		return marshalRaw(v.Raw)
	}
	o := NewOrderedObject()
	o.Set("type", json.RawMessage(`"command"`))
	id, e := json.Marshal(v.ID)
	if e != nil {
		return nil, e
	}
	o.Set("id", id)
	pr, e := json.Marshal(v.Protocol)
	if e != nil {
		return nil, e
	}
	o.Set("protocol", pr)
	if v.ClientID != nil {
		ci, e := json.Marshal(v.ClientID)
		if e != nil {
			return nil, e
		}
		o.Set("clientId", ci)
	}
	if v.Command == nil {
		return nil, fmt.Errorf("command envelope missing command")
	}
	c, e := json.Marshal(v.Command)
	if e != nil {
		return nil, e
	}
	o.Set("command", c)
	return json.Marshal(o)
}
func (v *DaemonCommandWire) UnmarshalJSON(b []byte) error {
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil {
		return fmt.Errorf("command wire must be object")
	}
	var typ string
	_ = json.Unmarshal(m["type"], &typ)
	if typ == "command" && len(m["command"]) > 0 {
		v.Envelope = new(DaemonCommandEnvelope)
		if err := json.Unmarshal(b, v.Envelope); err != nil {
			return err
		}
	} else {
		v.Command = new(DaemonCommand)
		if err := json.Unmarshal(b, v.Command); err != nil {
			return err
		}
	}
	v.Raw = append(v.Raw[:0], b...)
	return nil
}
func (v DaemonCommandWire) MarshalJSON() ([]byte, error) {
	if len(v.Raw) > 0 {
		return marshalRaw(v.Raw)
	}
	if v.Envelope != nil {
		return json.Marshal(v.Envelope)
	}
	if v.Command != nil {
		return json.Marshal(v.Command)
	}
	return nil, fmt.Errorf("command wire has no variant")
}
func (v *DaemonOutbound) UnmarshalJSON(b []byte) error {
	typ, e := validateTaggedPresentFields(b, "type", knownDaemonOutboundTypes, daemonOutboundRequiredFields)
	if e != nil {
		return e
	}
	if e = validateDaemonTaggedFieldTypes(b, "outbound", typ, daemonOutboundFieldKinds[typ]); e != nil {
		return e
	}
	v.Type = typ
	v.Raw = append(v.Raw[:0], b...)
	return nil
}
func (v DaemonOutbound) MarshalJSON() ([]byte, error) {
	if _, ok := daemonOutboundFieldKinds[v.Type]; !ok {
		return marshalRaw(v.Raw)
	}
	var fields OrderedObject
	if err := json.Unmarshal(v.Raw, &fields); err != nil {
		return nil, err
	}
	for _, field := range daemonOutboundFieldKinds[v.Type] {
		if len(field.kind) > 0 && field.kind[0] == '?' && string(fields.Values[field.name]) == "null" {
			delete(fields.Values, field.name)
		}
	}
	if v.Type == "session_list_item" {
		var session DaemonSavedSessionInfo
		if err := json.Unmarshal(fields.Values["session"], &session); err != nil {
			return nil, err
		}
		raw, err := json.Marshal(session)
		if err != nil {
			return nil, err
		}
		fields.Set("session", raw)
	}
	return json.Marshal(fields)
}
func (v *DaemonWorkerRosterOutbound) UnmarshalJSON(b []byte) error {
	typ, e := validateTaggedRequired(b, "type", knownDaemonWorkerTypes, map[string][]string{"roster_delta": {"entries"}})
	if e != nil {
		return e
	}
	if err := validateDaemonTaggedFieldTypes(b, "worker roster", typ, daemonWorkerRosterFieldKinds[typ]); err != nil {
		return err
	}
	type alias DaemonWorkerRosterOutbound
	var decoded alias
	known := []string{"type"}
	if typ == "roster_delta" {
		known = append(known, "entries", "removedAgentIds", "snapshot")
	}
	rest, e := decodeFlattened(b, &decoded, known...)
	if e != nil {
		return e
	}
	*v = DaemonWorkerRosterOutbound(decoded)
	v.Type = typ
	v.Rest = rest
	v.Raw = append(v.Raw[:0], b...)
	return nil
}
func (v DaemonWorkerRosterOutbound) MarshalJSON() ([]byte, error) {
	type alias DaemonWorkerRosterOutbound
	return marshalFlattened(alias(v), v.Rest)
}
func (v *DaemonWorkerFrameHeader) UnmarshalJSON(b []byte) error {
	kind, err := validateTaggedRequired(b, "kind", map[string]bool{"command": true, "outbound": true}, map[string][]string{"command": {"requestId", "commandType"}, "outbound": {"outboundType"}})
	if err != nil {
		return err
	}
	type alias DaemonWorkerFrameHeader
	var decoded alias
	known := []string{"kind"}
	if kind == "command" {
		known = append(known, "requestId", "commandType")
	} else {
		known = append(known, "requestId", "outboundType", "activeSessionId", "snapshotId", "sessionEventType", "payloadEncoding", "snapshotPurpose")
	}
	rest, err := decodeFlattened(b, &decoded, known...)
	if err != nil {
		return err
	}
	if decoded.PayloadEncoding != nil && *decoded.PayloadEncoding != PayloadEncodingJsonl && *decoded.PayloadEncoding != PayloadEncodingAssistantDelta {
		return fmt.Errorf("unknown payload encoding %q", *decoded.PayloadEncoding)
	}
	if decoded.SnapshotPurpose != nil && *decoded.SnapshotPurpose != SnapshotPurposeAttach && *decoded.SnapshotPurpose != SnapshotPurposeReplacement && *decoded.SnapshotPurpose != SnapshotPurposeCatchup {
		return fmt.Errorf("unknown snapshot purpose %q", *decoded.SnapshotPurpose)
	}
	*v = DaemonWorkerFrameHeader(decoded)
	v.Kind = kind
	v.Rest = rest
	v.Raw = append(v.Raw[:0], b...)
	return nil
}
func (v DaemonWorkerFrameHeader) MarshalJSON() ([]byte, error) {
	type alias DaemonWorkerFrameHeader
	return marshalFlattened(alias(v), v.Rest)
}
func (v *DaemonPeerCommand) UnmarshalJSON(b []byte) error {
	if e := taggedRaw(b, "type", map[string]bool{"peer_auth": true}); e != nil {
		return e
	}
	if e := validateDaemonTaggedFieldTypes(b, "peer command", "peer_auth", daemonPeerCommandFieldKinds["peer_auth"]); e != nil {
		return e
	}
	var m map[string]json.RawMessage
	_ = json.Unmarshal(b, &m)
	v.Type = "peer_auth"
	for k, dst := range map[string]any{"id": &v.ID, "grantId": &v.GrantID, "token": &v.Token, "workerInstanceId": &v.WorkerInstanceID, "purpose": &v.Purpose} {
		if raw := m[k]; len(raw) > 0 {
			if e := json.Unmarshal(raw, dst); e != nil {
				return e
			}
		}
	}
	if v.GrantID == "" || v.Token == "" || v.WorkerInstanceID == "" || v.Purpose == "" {
		return fmt.Errorf("peer_auth missing required fields")
	}
	v.Raw = append(v.Raw[:0], b...)
	return nil
}
func (v DaemonPeerCommand) MarshalJSON() ([]byte, error) { return marshalRaw(v.Raw) }
func (v *DaemonWorkerCommand) UnmarshalJSON(b []byte) error {
	var m map[string]json.RawMessage
	if e := json.Unmarshal(b, &m); e != nil {
		return e
	}
	var typ string
	_ = json.Unmarshal(m["type"], &typ)
	var err error
	typ, err = validateTaggedRequired(b, "type", knownDaemonWorkerCommandTypes, daemonWorkerCommandRequiredFields)
	if err != nil {
		return err
	}
	if err = validateDaemonTaggedFieldTypes(b, "worker command", typ, daemonWorkerCommandFieldKinds[typ]); err != nil {
		return err
	}
	v.Type = typ
	v.Raw = append(v.Raw[:0], b...)
	return nil
}
func (v DaemonWorkerCommand) MarshalJSON() ([]byte, error) { return marshalRaw(v.Raw) }
