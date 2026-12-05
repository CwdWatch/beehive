package core

import (
	"log"

	"github.com/csmoke66/beehive/internal/telemetry"
)

// CliBridgeWebTelemetryClient builds the interactive telemetry client used by web credential flows.
func CliBridgeWebTelemetryClient(cwd, agentDir string) *telemetry.TelemetryClient {
	config := telemetry.NewTelemetryClientConfig("disabled")
	config.BaseProperties = telemetry.BaseProperties("interactive")

	installID, err := telemetry.InstallID(agentDir)
	if err != nil {
		log.Printf("telemetry install id unavailable; telemetry disabled: %v", err)
		config.Sinks = []telemetry.TelemetrySink{telemetry.NoopSink{}}
	} else {
		config.InstallID = installID
		settings := CreateSettingsManager(cwd, agentDir)
		localMirror := true
		if settings.merged.telemetry != nil && settings.merged.telemetry.LocalMirror != nil {
			localMirror = *settings.merged.telemetry.LocalMirror
		}
		if localMirror {
			config.Sinks = []telemetry.TelemetrySink{telemetry.NewFileSink(agentDir)}
		} else {
			config.Sinks = []telemetry.TelemetrySink{}
		}
		config.Enabled = func() bool {
			return CliBridgeTelemetryEnabled(cwd, agentDir)
		}
	}
	return telemetry.NewTelemetryClient(config)
}

// CliBridgeTelemetryEnabled reads the live telemetry switch for CLI-owned flows.
func CliBridgeTelemetryEnabled(cwd, agentDir string) bool {
	settings := CreateSettingsManager(cwd, agentDir)
	return ResolveTelemetrySwitch(settings.TelemetryEnabledSetting()).Enabled()
}
