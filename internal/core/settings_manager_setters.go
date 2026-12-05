package core

import (
	"fmt"

	"github.com/csmoke66/beehive/internal/types"
)

func (m *SettingsManager) SetSteeringMode(mode QueueModeSetting) error {
	m.global.steeringMode = &mode
	return m.save("steeringMode")
}

func (m *SettingsManager) SetFollowUpMode(mode QueueModeSetting) error {
	m.global.followUpMode = &mode
	return m.save("followUpMode")
}

func (m *SettingsManager) SetDefaultThinkingLevel(level ThinkingLevelSetting) error {
	m.global.defaultThinkingLevel = &level
	return m.save("defaultThinkingLevel")
}

func (m *SettingsManager) SetTransport(transport TransportSetting) error {
	m.global.transport = &transport
	return m.save("transport")
}

func (m *SettingsManager) SetRlmMaxDepth(depth uint64) error {
	m.global.rlmMaxDepth = &depth
	return m.save("rlmMaxDepth")
}

func (m *SettingsManager) SetTelemetryEnabled(enabled bool) error {
	if m.global.telemetry == nil {
		m.global.telemetry = &TelemetrySettings{}
	}
	m.global.telemetry.Enabled = &enabled
	return m.save("telemetry.enabled")
}

func (m *SettingsManager) SetOnboardingShown(shown bool) error {
	m.global.onboardingShown = &shown
	return m.save("onboardingShown")
}

func (m *SettingsManager) SetDefaultServiceTierValue(tier types.ServiceTier) error {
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
	return m.save("defaultServiceTier")
}
