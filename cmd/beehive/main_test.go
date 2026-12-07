package main

import (
	"os"
	"testing"

	"github.com/csmoke66/beehive/internal/daemon"
)

func TestLaunchEnvironment(t *testing.T) {
	keys := []string{daemon.WorkerRoleEnv, daemon.WorkerTokenEnv, daemon.WorkerInstanceIDEnv, daemon.WorkerActiveSessionIDEnv, daemon.WorkerCwdEnv, daemon.WorkerSupervisorSocketEnv, daemon.WorkerSocketEnv, daemon.WorkerRecoveryJournalEnv, daemon.WorkerScriptEnv, daemon.WorkerTelemetryDisabledEnv, "BEEHIVE_INTERNAL_SESSION_LEASE_OWNER_ID", "BEEHIVE_INTERNAL_ORPHAN_PROCESS_JOURNAL"}
	for _, tc := range []struct {
		name string
		args []string
		keep bool
	}{
		{"package", []string{"--version"}, false}, {"daemon", []string{"--mode", "daemon"}, false}, {"headless", []string{"--mode", "rpc"}, false}, {"worker", []string{"worker"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, key := range keys {
				t.Setenv(key, "inherited")
			}
			t.Setenv("BEEHIVE_INTERNAL_WORKER_SUPERVISOR_LOST_EXIT_MS", "123")
			t.Setenv("BEEHIVE_PACKAGE_DIR", "package")
			prepareLaunchEnvironment(tc.args)
			for _, key := range keys {
				if _, ok := os.LookupEnv(key); ok != tc.keep {
					t.Errorf("%s present = %v, want %v", key, ok, tc.keep)
				}
			}
			for _, key := range []string{"BEEHIVE_INTERNAL_WORKER_SUPERVISOR_LOST_EXIT_MS", "BEEHIVE_PACKAGE_DIR"} {
				if _, ok := os.LookupEnv(key); !ok {
					t.Errorf("%s removed", key)
				}
			}
		})
	}
}
