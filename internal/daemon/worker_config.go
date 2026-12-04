package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type WorkerConfig struct {
	SocketPath           string
	SupervisorSocketPath string
	Token                string
	WorkerInstanceID     string
	ActiveSessionID      string
	AgentDir             string
	RecoveryJournalPath  string
	Script               json.RawMessage
	TelemetryDisabled    *bool
}

func WorkerConfigFromEnv() (WorkerConfig, error) {
	socket, ok := os.LookupEnv(WorkerSocketEnv)
	if !ok {
		return WorkerConfig{}, fmt.Errorf("worker socket path is required (%s)", WorkerSocketEnv)
	}
	token, ok := os.LookupEnv(WorkerTokenEnv)
	if !ok {
		return WorkerConfig{}, fmt.Errorf("worker authentication token is required")
	}
	active, ok := os.LookupEnv(WorkerActiveSessionIDEnv)
	if !ok {
		return WorkerConfig{}, fmt.Errorf("worker root active session id is required")
	}
	supervisor := os.Getenv(WorkerSupervisorSocketEnv)
	agentDir, err := AgentDir()
	if err != nil {
		return WorkerConfig{}, err
	}
	recovery, ok := os.LookupEnv(WorkerRecoveryJournalEnv)
	if !ok {
		recovery = filepath.Join(agentDir, "daemon-workers", active+RecoveryJournalSuffix)
	}
	var script json.RawMessage
	if path, exists := os.LookupEnv(WorkerScriptEnv); exists {
		if data, readErr := os.ReadFile(path); readErr == nil && json.Valid(data) {
			script = data
		}
	}
	var telemetry *bool
	if value, exists := os.LookupEnv(WorkerTelemetryDisabledEnv); exists {
		disabled := value == "1"
		telemetry = &disabled
	}
	return WorkerConfig{SocketPath: socket, SupervisorSocketPath: supervisor, Token: token,
		WorkerInstanceID: os.Getenv(WorkerInstanceIDEnv), ActiveSessionID: active, AgentDir: agentDir,
		RecoveryJournalPath: recovery, Script: script, TelemetryDisabled: telemetry}, nil
}
