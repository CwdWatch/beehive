package types

import (
	"encoding/json"
	"fmt"
)

var daemonCommandRequiredFields = map[string][]string{
	"abort":                         {"activeSessionId"},
	"abort_and_clear_queue":         {"activeSessionId"},
	"abort_and_send_queued":         {"activeSessionId"},
	"abort_bash":                    {"activeSessionId"},
	"abort_branch_summary":          {"activeSessionId"},
	"abort_compaction":              {"activeSessionId"},
	"abort_retry":                   {"activeSessionId"},
	"abort_side_question":           {"activeSessionId"},
	"ack_result":                    {"commandId"},
	"acquire_session_input_pause":   {"activeSessionId", "leaseKey"},
	"agent_messages_clear":          {"activeSessionId"},
	"agent_messages_pause":          {},
	"agent_messages_resume":         {},
	"agent_messages_status":         {},
	"append_custom_message":         {"activeSessionId", "message"},
	"attach":                        {"activeSessionId"},
	"cancel_prompt_admission":       {"activeSessionId", "admissionId"},
	"cancel_rlm_child":              {"activeSessionId", "childId"},
	"clear_queue":                   {"activeSessionId"},
	"compact":                       {"activeSessionId"},
	"complete_owned_session":        {"activeSessionId"},
	"create":                        {},
	"cron_add":                      {"activeSessionId", "schedule", "prompt"},
	"cron_cancel":                   {"jobId"},
	"cron_list":                     {},
	"cycle_model":                   {"activeSessionId"},
	"cycle_thinking_level":          {"activeSessionId"},
	"delete_rlm_subagent":           {"activeSessionId", "childId"},
	"delete_saved_session":          {"sessionPath"},
	"detach":                        {},
	"execute_bash":                  {"activeSessionId", "command"},
	"execute_bash_and_wait":         {"activeSessionId", "command"},
	"export_html":                   {"activeSessionId"},
	"export_jsonl":                  {"activeSessionId"},
	"factory_activity":              {"activeSessionId", "action"},
	"follow_up":                     {"activeSessionId", "message"},
	"fork":                          {"activeSessionId", "entryId"},
	"get_available_models":          {"activeSessionId"},
	"get_commands":                  {"activeSessionId"},
	"get_connection_state":          {"activeSessionId"},
	"get_context_tree":              {"activeSessionId"},
	"get_direct_worker_transport":   {"activeSessionId"},
	"get_last_assistant_text":       {"activeSessionId"},
	"get_mcp_connections":           {"activeSessionId"},
	"get_messages":                  {"activeSessionId"},
	"get_model_catalog":             {"activeSessionId"},
	"get_provider_status":           {},
	"get_queue":                     {"activeSessionId"},
	"get_resource_snapshot":         {"activeSessionId"},
	"get_rlm_children":              {"activeSessionId"},
	"get_rlm_max_depth_status":      {"activeSessionId"},
	"get_session_context":           {"activeSessionId"},
	"get_session_header":            {"activeSessionId"},
	"get_session_messages":          {"activeSessionId", "start", "limit", "roles"},
	"get_session_stats":             {"activeSessionId"},
	"get_session_tree":              {"activeSessionId"},
	"get_state":                     {"activeSessionId"},
	"get_system_prompt":             {"activeSessionId"},
	"get_tool_definition":           {"activeSessionId", "name"},
	"get_user_messages_for_forking": {"activeSessionId"},
	"get_worker_peer_transport":     {"workerToken", "targetActiveSessionId"},
	"get_workflow_run":              {"activeSessionId", "runId"},
	"goal_control":                  {"activeSessionId", "op"},
	"heartbeat_parse":               {"activeSessionId", "text"},
	"heartbeat_get":                 {"activeSessionId"},
	"heartbeat_manage":              {"activeSessionId", "jobId", "action"},
	"heartbeat_set":                 {"activeSessionId", "schedule", "prompt"},
	"heartbeat_update":              {"activeSessionId", "action"},
	"heartbeats_list":               {},
	"import_jsonl":                  {"activeSessionId", "inputPath"},
	"kill":                          {"activeSessionId"},
	"kill_kernel_bash":              {"activeSessionId", "activityId"},
	"kill_persistent_shell":         {"shellId"},
	"list":                          {},
	"list_agent_peers":              {},
	"list_kernel_bash":              {"activeSessionId"},
	"list_persistent_shells":        {},
	"list_saved_sessions":           {},
	"list_workflows":                {"activeSessionId"},
	"mark_anthropic_warning_shown":  {"activeSessionId"},
	"mutate_queued_message":         {"activeSessionId", "lane", "index", "expectedText", "mutation"},
	"navigate_tree":                 {"activeSessionId", "targetId"},
	"new_session":                   {"activeSessionId"},
	"promote_owned_session":         {"activeSessionId"},
	"prompt":                        {"activeSessionId", "message"},
	"prompt_and_wait":               {"activeSessionId", "message"},
	"reattach":                      {"activeSessionId", "targetActiveSessionId"},
	"refine":                        {"activeSessionId"},
	"release_session_input_pause":   {"activeSessionId", "pauseId"},
	"reload":                        {"activeSessionId"},
	"remove_mcp_connection":         {"activeSessionId", "server"},
	"rename":                        {"activeSessionId", "name"},
	"rename_saved_session":          {"sessionPath", "name"},
	"replace_acp_mcp_servers":       {"activeSessionId", "ownerId", "servers"},
	"restart":                       {},
	"restore_actions":               {"activeSessionId", "snapshot"},
	"restore_next_turn":             {"activeSessionId", "messages"},
	"resume_queue":                  {"activeSessionId"},
	"retry_worker":                  {"activeSessionId"},
	"roster_subscribe":              {},
	"roster_unsubscribe":            {},
	"run_workflow":                  {"activeSessionId", "name", "input"},
	"search_session_content":        {"query"},
	"send_message":                  {"targetActiveSessionId", "message"},
	"session_prompt_segments":       {"activeSessionId"},
	"set_auto_compaction":           {"activeSessionId", "enabled"},
	"set_auto_retry":                {"activeSessionId", "enabled"},
	"set_follow_up_mode":            {"activeSessionId", "mode"},
	"set_mcp_static_token":          {"activeSessionId", "server", "token"},
	"set_model":                     {"activeSessionId", "provider", "modelId"},
	"set_rlm_max_depth":             {"activeSessionId", "maxDepth"},
	"set_scoped_models":             {"activeSessionId", "scopedModels"},
	"set_service_tier":              {"activeSessionId"},
	"set_session_context":           {"activeSessionId", "messages"},
	"set_session_cwd":               {"activeSessionId", "cwd"},
	"set_session_entry_label":       {"activeSessionId", "entryId"},
	"set_session_name":              {"activeSessionId", "name"},
	"set_steering_mode":             {"activeSessionId", "mode"},
	"set_thinking_level":            {"activeSessionId"},
	"set_transport":                 {"activeSessionId", "transport"},
	"shutdown":                      {},
	"start_side_question":           {"activeSessionId"},
	"steer":                         {"activeSessionId", "message"},
	"switch_session":                {"activeSessionId", "sessionPath"},
	"tail_kernel_bash":              {"activeSessionId", "activityId"},
	"tail_persistent_shell":         {"shellId", "lines"},
	"wait_for_headless_completion":  {"activeSessionId"},
	"wait_for_idle":                 {"activeSessionId"},
	"worker_idle_passivation":       {"workerToken"},
	"worker_register":               {"activeSessionId", "socketPath", "workerInstanceId", "token", "pid"},
	"worker_roster_delta":           {"workerToken", "summary"},
}
var daemonOutboundRequiredFields = map[string][]string{
	"daemon_closing":          {"reason"},
	"daemon_hello":            {"socketPath", "protocol", "clientId", "serverCapabilities"},
	"heartbeats_changed":      {},
	"response":                {},
	"roster_update":           {"changed"},
	"session_attached":        {"activeSessionId", "state", "messages"},
	"session_binding":         {"previousActiveSessionId", "activeSessionId"},
	"session_closed":          {"activeSessionId", "reason"},
	"session_detached":        {"activeSessionId"},
	"session_event":           {"activeSessionId", "event"},
	"session_list_item":       {"command", "session"},
	"session_list_progress":   {"command", "loaded", "total"},
	"session_replaced":        {"activeSessionId", "state", "messages"},
	"session_resynced":        {"activeSessionId", "snapshot"},
	"session_snapshot_begin":  {"activeSessionId", "snapshotId", "messageCount", "targetChunkBytes"},
	"session_snapshot_chunk":  {"activeSessionId", "snapshotId", "index", "messages"},
	"session_snapshot_end":    {"activeSessionId", "snapshotId", "chunkCount", "lastEventSequence"},
	"session_snapshot_failed": {"activeSessionId", "snapshotId", "error"},
	"side_question_event":     {"activeSessionId", "event"},
}
var daemonWorkerCommandRequiredFields = map[string][]string{
	"worker_archive_and_shutdown":    {},
	"worker_auth":                    {"token", "supervisorGeneration", "supervisorPid", "supervisorSocketPath"},
	"worker_cancel_update":           {},
	"worker_commit_update":           {},
	"worker_deliver_message":         {"targetActiveSessionId", "message", "sender"},
	"worker_passivate_idle_children": {"idleEvictionMinutes", "now", "limit"},
	"worker_prepare_update":          {},
	"worker_register_peer_transport": {"grant"},
	"worker_subscribe":               {"activeSessionId"},
	"worker_unsubscribe":             {"activeSessionId"},
}

func validateTaggedPresentFields(raw json.RawMessage, tag string, allowed map[string]bool, required map[string][]string) (string, error) {
	if err := taggedRaw(raw, tag, allowed); err != nil {
		return "", err
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return "", err
	}
	var typ string
	_ = json.Unmarshal(object[tag], &typ)
	for _, field := range required[typ] {
		if len(object[field]) == 0 {
			return typ, fmt.Errorf("%s command missing required field %s", typ, field)
		}
	}
	return typ, nil
}

func validateTaggedRequired(raw json.RawMessage, tag string, allowed map[string]bool, required map[string][]string) (string, error) {
	if err := taggedRaw(raw, tag, allowed); err != nil {
		return "", err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", err
	}
	var typ string
	_ = json.Unmarshal(m[tag], &typ)
	for _, field := range required[typ] {
		if len(m[field]) == 0 || string(m[field]) == "null" {
			return typ, fmt.Errorf("%s command missing required field %s", typ, field)
		}
	}
	return typ, nil
}
