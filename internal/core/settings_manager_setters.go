package core

import (
	"fmt"

	"github.com/csmoke66/beehive/internal/types"
)

func (m *SettingsManager) SetSteeringMode(mode QueueModeSetting) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.steeringMode = &mode
	return m.save(before, "steeringMode")
}

func (m *SettingsManager) SetFollowUpMode(mode QueueModeSetting) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.followUpMode = &mode
	return m.save(before, "followUpMode")
}

func (m *SettingsManager) SetDefaultThinkingLevel(level ThinkingLevelSetting) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.defaultThinkingLevel = &level
	return m.save(before, "defaultThinkingLevel")
}

func (m *SettingsManager) SetTransport(transport TransportSetting) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.transport = &transport
	return m.save(before, "transport")
}

func (m *SettingsManager) SetRlmMaxDepth(depth uint64) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.rlmMaxDepth = &depth
	return m.save(before, "rlmMaxDepth")
}

func (m *SettingsManager) SetTelemetryEnabled(enabled bool) error {
	before := DeepMerge(Settings{}, m.global)
	if m.global.telemetry == nil {
		m.global.telemetry = &TelemetrySettings{}
	}
	m.global.telemetry.Enabled = &enabled
	return m.save(before, "telemetry.enabled")
}

func (m *SettingsManager) SetOnboardingShown(shown bool) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.onboardingShown = &shown
	return m.save(before, "onboardingShown")
}

func (m *SettingsManager) SetDefaultServiceTierValue(tier types.ServiceTier) error {
	before := DeepMerge(Settings{}, m.global)
	var name string
	switch tier {
	case types.ServiceTierAuto:
		name = "auto"
	case types.ServiceTierDefault:
		name = "default"
	case types.ServiceTierFlex:
		name = "flex"
	case types.ServiceTierScale:
		name = "scale"
	case types.ServiceTierPriority:
		name = "priority"
	}
	if name == "" {
		return fmt.Errorf("unknown service tier: %q", tier)
	}
	m.global.defaultServiceTier = &name
	return m.save(before, "defaultServiceTier")
}
