package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type StartupStage struct {
	Stage       string `json:"stage"`
	Outcome     string `json:"outcome"`
	DurationMS  uint64 `json:"durationMs,omitempty"`
	StartupKind string `json:"startupKind,omitempty"`
	TimingScope string `json:"timingScope,omitempty"`
}

func StartupTelemetryEnabled(agentDir string) bool {
	if IsTruthyEnvFlag(os.Getenv("DO_NOT_TRACK")) {
		return false
	}
	b, e := os.ReadFile(filepath.Join(agentDir, "settings.json"))
	if e != nil {
		return true
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return true
	}
	if v, ok := m["telemetryDisabled"].(bool); ok && v {
		return false
	}
	if v, ok := m["telemetry"].(bool); ok {
		return v
	}
	return true
}
