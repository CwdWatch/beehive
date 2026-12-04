package daemon

import "os"

const (
	WorkerRoleEnv                 = "BEEHIVE_INTERNAL_DAEMON_WORKER"
	WorkerTokenEnv                = "BEEHIVE_INTERNAL_DAEMON_WORKER_TOKEN"
	WorkerInstanceIDEnv           = "BEEHIVE_INTERNAL_DAEMON_WORKER_INSTANCE_ID"
	WorkerActiveSessionIDEnv      = "BEEHIVE_INTERNAL_DAEMON_WORKER_ACTIVE_SESSION_ID"
	WorkerCwdEnv                  = "BEEHIVE_INTERNAL_DAEMON_WORKER_CWD"
	WorkerSupervisorSocketEnv     = "BEEHIVE_INTERNAL_DAEMON_SUPERVISOR_SOCKET"
	WorkerRecoveryJournalEnv      = "BEEHIVE_INTERNAL_DAEMON_WORKER_RECOVERY_JOURNAL"
	WorkerScriptEnv               = "BEEHIVE_INTERNAL_DAEMON_WORKER_SCRIPT"
	WorkerSocketEnv               = "BEEHIVE_INTERNAL_DAEMON_WORKER_SOCKET"
	WorkerTelemetryDisabledEnv    = "BEEHIVE_INTERNAL_DAEMON_WORKER_TELEMETRY_DISABLED"
	WorkerSupervisorLostExitMsEnv = "BEEHIVE_INTERNAL_WORKER_SUPERVISOR_LOST_EXIT_MS"
)

var inheritedWorkerEnv = []string{
	WorkerRoleEnv, WorkerTokenEnv, WorkerInstanceIDEnv, WorkerActiveSessionIDEnv,
	WorkerCwdEnv, WorkerSupervisorSocketEnv, WorkerSocketEnv, WorkerRecoveryJournalEnv,
	WorkerScriptEnv, WorkerTelemetryDisabledEnv,
	"BEEHIVE_INTERNAL_SESSION_LEASE_OWNER_ID", "BEEHIVE_INTERNAL_KERNEL_ORPHAN_PROCESS_JOURNAL",
}

// StripInheritedWorkerEnv removes worker identity inherited by nested processes.
func StripInheritedWorkerEnv() {
	for _, key := range inheritedWorkerEnv {
		_ = os.Unsetenv(key)
	}
}
