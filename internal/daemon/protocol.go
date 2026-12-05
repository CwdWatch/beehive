package daemon

import (
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
	"sync"
)

const DaemonCommandEnvelopeMinProtocolVersion = types.DaemonProtocolVersion

var daemonProductVersion struct {
	sync.RWMutex
	value string
}

func ConfigureAppVersion(version string) error {
	daemonProductVersion.Lock()
	defer daemonProductVersion.Unlock()
	if daemonProductVersion.value != "" && daemonProductVersion.value != version {
		return fmt.Errorf("daemon product version was already configured differently")
	}
	daemonProductVersion.value = version
	return nil
}
func AppVersion() string {
	daemonProductVersion.RLock()
	defer daemonProductVersion.RUnlock()
	if daemonProductVersion.value != "" {
		return daemonProductVersion.value
	}
	return "0.1.0"
}

var KnownCommandTypes = []string{
	"ack_result",
	"list",
	"list_agent_peers",
	"get_direct_worker_transport",
	"roster_subscribe",
	"roster_unsubscribe",
	"list_saved_sessions",
	"create",
	"attach",
	"reattach",
	"detach",
	"complete_owned_session",
	"promote_owned_session",
	"kill",
	"rename",
	"prompt",
	"cancel_prompt_admission",
	"prompt_and_wait",
	"steer",
	"follow_up",
	"restore_next_turn",
	"restore_actions",
	"append_custom_message",
	"resume_queue",
	"send_message",
	"agent_messages_status",
	"agent_messages_pause",
	"agent_messages_resume",
	"agent_messages_clear",
	"abort",
	"abort_and_send_queued",
	"start_side_question",
	"abort_side_question",
	"execute_bash",
	"execute_bash_and_wait",
	"abort_bash",
	"cancel_rlm_child",
	"delete_rlm_subagent",
	"wait_for_idle",
	"wait_for_headless_completion",
	"get_session_header",
	"get_state",
	"get_connection_state",
	"get_messages",
	"get_rlm_children",
	"run_workflow",
	"goal_control",
	"list_workflows",
	"get_session_stats",
	"get_context_tree",
	"get_commands",
	"get_resource_snapshot",
	"replace_acp_mcp_servers",
	"get_model_catalog",
	"get_available_models",
	"get_queue",
	"mutate_queued_message",
	"clear_queue",
	"abort_and_clear_queue",
	"acquire_session_input_pause",
	"release_session_input_pause",
	"cron_list",
	"heartbeats_list",
	"heartbeat_manage",
	"cron_add",
	"cron_cancel",
	"heartbeat_get",
	"heartbeat_set",
	"heartbeat_update",
	"set_model",
	"cycle_model",
	"set_scoped_models",
	"set_thinking_level",
	"cycle_thinking_level",
	"set_service_tier",
	"set_transport",
	"set_steering_mode",
	"set_follow_up_mode",
	"set_auto_compaction",
	"set_auto_retry",
	"compact",
	"refine",
	"abort_compaction",
	"abort_branch_summary",
	"abort_retry",
	"reload",
	"new_session",
	"switch_session",
	"fork",
	"navigate_tree",
	"import_jsonl",
	"export_html",
	"export_jsonl",
	"set_session_name",
	"get_rlm_max_depth_status",
	"set_rlm_max_depth",
	"rename_saved_session",
	"delete_saved_session",
	"get_session_context",
	"set_session_context",
	"set_session_cwd",
	"get_session_tree",
	"get_user_messages_for_forking",
	"get_last_assistant_text",
	"get_system_prompt",
	"session_prompt_segments",
	"get_tool_definition",
	"set_session_entry_label",
	"retry_worker",
	"restart",
	"shutdown",
	"list_kernel_bash",
	"tail_kernel_bash",
	"kill_kernel_bash",
	"worker_register",
	"worker_roster_delta",
	"get_worker_peer_transport",
	"get_mcp_connections",
	"set_mcp_static_token",
	"remove_mcp_connection",
	"mark_anthropic_warning_shown",
	"list_persistent_shells",
	"get_provider_status",
	"tail_persistent_shell",
	"kill_persistent_shell",
	"get_session_messages",
	"search_session_content",
}

func IsKnownCommandType(value string) bool {
	for _, known := range KnownCommandTypes {
		if value == known {
			return true
		}
	}
	return false
}
func StringOrEmpty(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	return ""
}
func CurrentProtocolInfo() types.DaemonProtocolInfo {
	return types.DaemonProtocolInfo{Name: types.DaemonProtocolName, Version: types.DaemonProtocolVersion}
}

func CreateDaemonEventMeta(activeSessionID string, sequence uint64, emittedAt *string, generation *string) types.DaemonEventMeta {
	active := activeSessionID
	seq := sequence
	gen := activeSessionID
	if generation != nil {
		gen = *generation
	}
	at := NowISO()
	if emittedAt != nil {
		at = *emittedAt
	}
	return types.DaemonEventMeta{ID: fmt.Sprintf("%s:%d", activeSessionID, sequence), Protocol: CurrentProtocolInfo(), ActiveSessionID: &active, Sequence: &seq, Cursor: &types.DaemonEventCursor{Generation: gen, Sequence: sequence}, EmittedAt: at}
}

var SupportedClientCapabilities = []string{"attach_snapshot", "event_sequence", "slim_attach", "chunked_snapshot", "client_owned_sessions", "elide_snapshot_images", "windowed_snapshot"}

func NormalizeClientCapabilities(input []string) []string {
	out := []string{}
	for _, v := range input {
		for _, allowed := range SupportedClientCapabilities {
			if v == allowed {
				out = append(out, v)
				break
			}
		}
	}
	return out
}
func DefaultClientCapabilities() []string { return []string{"attach_snapshot", "event_sequence"} }

type DaemonEnvelopeParseError struct {
	Kind, Message  string
	MinimumVersion uint64
}

func (e DaemonEnvelopeParseError) Error() string { return e.Message }

type ParsedDaemonCommand struct {
	ID       string
	Protocol types.DaemonProtocolInfo
	ClientID *string
	Command  json.RawMessage
	Type     string
}

func ParseDaemonCommandLine(line string) (ParsedDaemonCommand, error) {
	var value map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &value); err != nil {
		return ParsedDaemonCommand{}, DaemonEnvelopeParseError{Kind: "invalid", Message: fmt.Sprintf("invalid JSON: %v", err)}
	}
	var id string
	var protocol types.DaemonProtocolInfo
	var clientID *string
	var command json.RawMessage
	var typ string
	_ = json.Unmarshal(value["type"], &typ)
	if typ == "command" {
		if err := json.Unmarshal(value["id"], &id); err != nil || id == "" {
			return ParsedDaemonCommand{}, DaemonEnvelopeParseError{Kind: "invalid", Message: "command envelope is missing id"}
		}
		var raw json.RawMessage
		if raw, ok := value["protocol"]; !ok || json.Unmarshal(raw, &protocol) != nil {
			return ParsedDaemonCommand{}, DaemonEnvelopeParseError{Kind: "protocol_too_old", Message: "command protocol is missing", MinimumVersion: DaemonCommandEnvelopeMinProtocolVersion}
		}
		if protocol.Name != types.DaemonProtocolName || protocol.Version < DaemonCommandEnvelopeMinProtocolVersion || protocol.Version > types.DaemonProtocolVersion {
			return ParsedDaemonCommand{}, DaemonEnvelopeParseError{Kind: "protocol_too_old", Message: "unsupported daemon protocol", MinimumVersion: DaemonCommandEnvelopeMinProtocolVersion}
		}
		if raw, ok := value["clientId"]; ok && string(raw) != "null" {
			var client string
			if json.Unmarshal(raw, &client) != nil {
				return ParsedDaemonCommand{}, DaemonEnvelopeParseError{Kind: "invalid", Message: "clientId must be a string"}
			}
			clientID = &client
		}
		command = value["command"]
		if len(command) == 0 {
			return ParsedDaemonCommand{}, DaemonEnvelopeParseError{Kind: "invalid", Message: "command envelope is missing command"}
		}
		id = stringsOrEmpty(id)
	} else {
		if raw := value["id"]; len(raw) > 0 {
			_ = json.Unmarshal(raw, &id)
		}
		protocol = CurrentProtocolInfo()
		command, _ = json.Marshal(value)
	}
	var commandObject map[string]json.RawMessage
	if json.Unmarshal(command, &commandObject) != nil {
		commandObject = map[string]json.RawMessage{}
	}
	var commandType string
	_ = json.Unmarshal(commandObject["type"], &commandType)
	if commandType == "" {
		commandType = "unknown"
	}
	if !IsKnownCommandType(commandType) {
		return ParsedDaemonCommand{}, DaemonEnvelopeParseError{Kind: "unknown_command", Message: commandType}
	}
	return ParsedDaemonCommand{ID: id, Protocol: protocol, ClientID: clientID, Command: command, Type: commandType}, nil
}
func stringsOrEmpty(s string) string { return s }

func DefaultServerCapabilities() []types.DaemonServerCapability {
	values := append([]types.DaemonServerCapability(nil), SupportedClientCapabilities...)
	values = append(values, "delete_rlm_subagent", "heartbeat_catalog", "heartbeat_management", "heartbeat_edit", "model_catalog", "side_question_transcript", "transient_bash", "kernel_bash_activity", "persistent_shells", "session_content_search", "provider_status", "factory_activity", "session_input_admission", "prompt_admission_cancellation", "owned_prompt_cancellation", "queue_message_mutation", "authoritative_child_roster", "owned_session_recovery_context", "rlm_quiescence_barrier", "session_input_pause", "acp_mcp_servers", "abort_and_send_queued", "agent_roster", "direct_peer_transport")
	return values
}
