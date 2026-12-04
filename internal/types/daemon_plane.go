package types

import "strings"

type DaemonCommandPlane string

const (
	DaemonCommandPlaneSession DaemonCommandPlane = "session"
	DaemonCommandPlaneControl DaemonCommandPlane = "control"
)

var sessionPlaneCommands = map[string]bool{}

func init() {
	for _, v := range strings.Fields("attach detach prompt cancel_prompt_admission prompt_and_wait steer follow_up restore_next_turn restore_actions append_custom_message resume_queue abort abort_and_send_queued start_side_question abort_side_question execute_bash abort_bash list_kernel_bash tail_kernel_bash kill_kernel_bash cancel_rlm_child delete_rlm_subagent wait_for_idle wait_for_headless_completion get_session_header get_state get_connection_state get_messages get_rlm_children run_workflow get_workflow_run list_workflows goal_control get_session_stats get_context_tree get_commands get_resource_snapshot get_mcp_connections replace_acp_mcp_servers get_model_catalog get_available_models get_queue mutate_queued_message clear_queue abort_and_clear_queue acquire_session_input_pause release_session_input_pause set_model cycle_model set_scoped_models set_thinking_level set_service_tier cycle_thinking_level set_transport set_steering_mode set_follow_up_mode set_auto_compaction set_auto_retry compact refine abort_compaction abort_branch_summary abort_retry execute_bash_and_wait reload new_session switch_session fork navigate_tree import_jsonl export_html export_jsonl get_rlm_max_depth_status set_rlm_max_depth get_session_context set_session_context set_session_cwd get_session_tree get_user_messages_for_forking get_last_assistant_text get_system_prompt session_prompt_segments get_tool_definition set_session_entry_label") {
		sessionPlaneCommands[v] = true
	}
}
func CommandPlane(t string) DaemonCommandPlane {
	if sessionPlaneCommands[t] {
		return DaemonCommandPlaneSession
	}
	return DaemonCommandPlaneControl
}
func IsSessionPlaneDaemonCommand(t string) bool { return CommandPlane(t) == DaemonCommandPlaneSession }
