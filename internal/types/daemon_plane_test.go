package types

import "testing"

func TestDaemonCommandPlane(t *testing.T) {
	for _, command := range []string{"attach", "detach", "prompt", "prompt_and_wait", "get_state", "get_last_assistant_text", "start_side_question"} {
		if !IsSessionPlaneDaemonCommand(command) || CommandPlane(command) != DaemonCommandPlaneSession {
			t.Errorf("%q is not assigned to the session plane", command)
		}
	}
	for _, command := range []string{"list", "get_direct_worker_transport", "create", "kill", "rename", "set_session_name", "shutdown", "restart", "retry_worker", "not_a_command"} {
		if IsSessionPlaneDaemonCommand(command) || CommandPlane(command) != DaemonCommandPlaneControl {
			t.Errorf("%q is not assigned to the control plane", command)
		}
	}
}
