package core

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/csmoke66/beehive/internal/telemetry"
	"github.com/csmoke66/beehive/internal/types"
)

// TelemetryStatusText reports the effective telemetry switch and existing installation ID.
func TelemetryStatusText(settings *SettingsManager, agentDir string) string {
	switchState := resolveTelemetrySwitch(settings)
	state := "off"
	if switchState.enabled {
		state = "on"
	}
	installationID := telemetry.ExistingInstallID(agentDir)
	if installationID == "" {
		installationID = "not created yet"
	}
	return fmt.Sprintf("Telemetry is %s (%s).\nEvents stay on this machine.\nInstallation id: %s", state, switchState.reason, installationID)
}

// SetTelemetryEnabledText persists the requested setting and reports any higher-priority override.
func SetTelemetryEnabledText(settings *SettingsManager, agentDir string, enabled bool) (string, error) {
	if err := settings.SetTelemetryEnabled(enabled); err != nil {
		return "", err
	}
	reopened := settings.Reopen()
	switchState := resolveTelemetrySwitch(reopened)
	requested := "off"
	if enabled {
		requested = "on"
	}
	var headline string
	if switchState.enabled == enabled {
		if enabled {
			headline = "Telemetry turned on."
		} else {
			headline = "Telemetry turned off. Nothing more is sent; unsent events are dropped."
		}
	} else {
		current := "off"
		if switchState.enabled {
			current = "on"
		}
		reason := switchState.reason
		if switchState.settings {
			reason = "a project setting overrides it"
		}
		headline = fmt.Sprintf("Saved telemetry %s in settings, but it stays %s (%s).", requested, current, reason)
	}
	return headline + "\n" + TelemetryStatusText(reopened, agentDir), nil
}

type resolvedTelemetrySwitch struct {
	enabled  bool
	reason   string
	settings bool
}

func resolveTelemetrySwitch(settings *SettingsManager) resolvedTelemetrySwitch {
	for _, variable := range []string{"BEEHIVE_OFFLINE", "DO_NOT_TRACK"} {
		value, present := os.LookupEnv(variable)
		if present {
			if override := telemetry.ParseBoolOverride(&value); override != nil && *override {
				return resolvedTelemetrySwitch{reason: "forced off by " + variable}
			}
		}
	}
	if value, present := os.LookupEnv("BEEHIVE_TELEMETRY"); present {
		if override := telemetry.ParseBoolOverride(&value); override != nil {
			forcedState := "off"
			forcedValue := "0"
			if *override {
				forcedState = "on"
				forcedValue = "1"
			}
			return resolvedTelemetrySwitch{enabled: *override, reason: fmt.Sprintf("forced %s by BEEHIVE_TELEMETRY=%s", forcedState, forcedValue)}
		}
	}
	if setting := settings.TelemetryEnabledSetting(); setting != nil {
		enabled := settings.GetTelemetryEnabled()
		reason := "turned off in settings"
		if enabled {
			reason = "turned on in settings"
		}
		return resolvedTelemetrySwitch{enabled: enabled, reason: reason, settings: true}
	}
	return resolvedTelemetrySwitch{enabled: true, reason: "on by default"}
}

// NewModelRegistryFromAgentDir loads the compiled catalog plus the agent directory's model/auth settings.
func NewModelRegistryFromAgentDir(agentDir string) (*ModelRegistry, error) {
	registry := NewFileModelRegistry(NewFileAuthStorage(agentDir, nil), filepath.Join(agentDir, "models.json"))
	if loadError := registry.GetError(); loadError != nil {
		return nil, fmt.Errorf("%s", *loadError)
	}
	return registry, nil
}

// SetSessionSubagentModels persists exact model selectors for a session's owning policy.
func SetSessionSubagentModels(log string, models []string) error {
	_, err := SetSubagentModelSelectors(log, models)
	return err
}

// SetSessionSubagentEffort persists the sub-agent effort override without changing its model policy.
func SetSessionSubagentEffort(log string, effort *types.ModelThinkingLevel) error {
	var setting *ThinkingLevelSetting
	if effort != nil {
		converted := ThinkingLevelSettingFromModelLevel(*effort)
		setting = &converted
	}
	_, err := SetSubagentEffort(log, setting)
	return err
}

// ReadSessionHeaderMetadata reads the persisted session header metadata.
func ReadSessionHeaderMetadata(path string) (SessionHeaderMetadata, bool) {
	return ReadSessionHeader(path)
}

// SessionSubagentPolicyOwnerLog resolves the session log that owns a descendant's policy.
func SessionSubagentPolicyOwnerLog(sessionFile string, depth uint64) (string, error) {
	if depth > uint64(^uint32(0)) {
		return "", fmt.Errorf("RLM depth %d exceeds the supported session depth", depth)
	}
	return OwnerSessionLog(sessionFile, uint32(depth))
}
