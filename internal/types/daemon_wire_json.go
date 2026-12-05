package types

import (
	"encoding/json"
	"fmt"
)

var knownDaemonCommandTypes = map[string]bool{"abort": true, "abort_and_clear_queue": true, "abort_and_send_queued": true, "abort_bash": true, "abort_branch_summary": true, "abort_compaction": true, "abort_retry": true, "abort_side_question": true, "ack_result": true, "acquire_session_input_pause": true, "agent_messages_clear": true, "agent_messages_pause": true, "agent_messages_resume": true, "agent_messages_status": true, "append_custom_message": true, "attach": true, "cancel_prompt_admission": true, "cancel_rlm_child": true, "clear_queue": true, "compact": true, "complete_owned_session": true, "create": true, "cron_add": true, "cron_cancel": true, "cron_list": true, "cycle_model": true, "cycle_thinking_level": true, "delete_rlm_subagent": true, "delete_saved_session": true, "detach": true, "execute_bash": true, "execute_bash_and_wait": true, "export_html": true, "export_jsonl": true, "factory_activity": true, "follow_up": true, "fork": true, "get_available_models": true, "get_commands": true, "get_connection_state": true, "get_context_tree": true, "get_direct_worker_transport": true, "get_last_assistant_text": true, "get_mcp_connections": true, "get_messages": true, "get_model_catalog": true, "get_provider_status": true, "get_queue": true, "get_resource_snapshot": true, "get_rlm_children": true, "get_rlm_max_depth_status": true, "get_session_context": true, "get_session_header": true, "get_session_messages": true, "get_session_stats": true, "get_session_tree": true, "get_state": true, "get_system_prompt": true, "get_tool_definition": true, "get_user_messages_for_forking": true, "get_worker_peer_transport": true, "get_workflow_run": true, "goal_control": true, "heartbeat_get": true, "heartbeat_manage": true, "heartbeat_set": true, "heartbeat_update": true, "heartbeats_list": true, "import_jsonl": true, "kill": true, "kill_kernel_bash": true, "kill_persistent_shell": true, "list": true, "list_agent_peers": true, "list_kernel_bash": true, "list_persistent_shells": true, "list_saved_sessions": true, "list_workflows": true, "mark_anthropic_warning_shown": true, "mutate_queued_message": true, "navigate_tree": true, "new_session": true, "promote_owned_session": true, "prompt": true, "prompt_and_wait": true, "reattach": true, "refine": true, "release_session_input_pause": true, "reload": true, "remove_mcp_connection": true, "rename": true, "rename_saved_session": true, "replace_acp_mcp_servers": true, "restart": true, "restore_actions": true, "restore_next_turn": true, "resume_queue": true, "retry_worker": true, "roster_subscribe": true, "roster_unsubscribe": true, "run_workflow": true, "search_session_content": true, "send_message": true, "session_prompt_segments": true, "set_auto_compaction": true, "set_auto_retry": true, "set_follow_up_mode": true, "set_mcp_static_token": true, "set_model": true, "set_rlm_max_depth": true, "set_scoped_models": true, "set_service_tier": true, "set_session_context": true, "set_session_cwd": true, "set_session_entry_label": true, "set_session_name": true, "set_steering_mode": true, "set_thinking_level": true, "set_transport": true, "shutdown": true, "start_side_question": true, "steer": true, "switch_session": true, "tail_kernel_bash": true, "tail_persistent_shell": true, "wait_for_headless_completion": true, "wait_for_idle": true, "worker_idle_passivation": true, "worker_register": true, "worker_roster_delta": true}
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
	typ, e := validateTaggedRequired(b, "type", knownDaemonCommandTypes, daemonCommandRequiredFields)
	if e != nil {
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
	if len(m["id"]) == 0 || json.Unmarshal(m["id"], &v.ID) != nil {
		return fmt.Errorf("command envelope missing id")
	}
	if len(m["protocol"]) == 0 || json.Unmarshal(m["protocol"], &v.Protocol) != nil || v.Protocol.Name == "" || v.Protocol.Version == 0 {
		return fmt.Errorf("command envelope has invalid protocol")
	}
	v.Type = DaemonCommandFrameTypeCommand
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
	typ, e := validateTaggedRequired(b, "type", knownDaemonOutboundTypes, daemonOutboundRequiredFields)
	if e != nil {
		return e
	}
	v.Type = typ
	v.Raw = append(v.Raw[:0], b...)
	return nil
}
func (v DaemonOutbound) MarshalJSON() ([]byte, error) { return marshalRaw(v.Raw) }
func (v *DaemonWorkerRosterOutbound) UnmarshalJSON(b []byte) error {
	typ, e := validateTaggedRequired(b, "type", knownDaemonWorkerTypes, map[string][]string{"roster_delta": {"entries"}})
	if e != nil {
		return e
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
	v.Type = typ
	v.Raw = append(v.Raw[:0], b...)
	return nil
}
func (v DaemonWorkerCommand) MarshalJSON() ([]byte, error) { return marshalRaw(v.Raw) }
