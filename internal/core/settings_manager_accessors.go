package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

func (m *SettingsManager) GetCodeBlockIndent() string {
	if m.merged.markdown != nil && m.merged.markdown.CodeBlockIndent != nil {
		return *m.merged.markdown.CodeBlockIndent
	}
	return "  "
}

func (m *SettingsManager) GetFullscreenMouse() bool {
	return m.merged.terminal == nil || m.merged.terminal.FullscreenMouse == nil || *m.merged.terminal.FullscreenMouse
}

func (m *SettingsManager) GetShowImages() bool {
	return m.merged.terminal == nil || m.merged.terminal.ShowImages == nil || *m.merged.terminal.ShowImages
}

func (m *SettingsManager) GetTreeFilterMode() string {
	if m.merged.treeFilterMode != nil {
		switch *m.merged.treeFilterMode {
		case "default", "no-tools", "user-only", "labeled-only", "all":
			return *m.merged.treeFilterMode
		}
	}
	return "user-only"
}

func (m *SettingsManager) GetBranchSummarySkipPrompt() bool {
	return m.merged.branchSummary != nil && m.merged.branchSummary.SkipPrompt != nil && *m.merged.branchSummary.SkipPrompt
}

func (m *SettingsManager) GetCompactionKeepRecentTokens() uint64 {
	if m.merged.compaction != nil && m.merged.compaction.KeepRecentTokens != nil {
		return *m.merged.compaction.KeepRecentTokens
	}
	return DefaultKeepRecentTokens
}

func (m *SettingsManager) GetOnboardingShown() bool {
	if m.merged.onboardingShown != nil {
		return *m.merged.onboardingShown
	}
	return m.merged.onboardingCompleted != nil && *m.merged.onboardingCompleted
}

func (m *SettingsManager) GetDefaultServiceTier() types.ServiceTier {
	if m.merged.defaultServiceTier != nil {
		switch strings.ToLower(strings.TrimSpace(*m.merged.defaultServiceTier)) {
		case "auto":
			return types.ServiceTierAuto
		case "flex":
			return types.ServiceTierFlex
		case "scale":
			return types.ServiceTierScale
		case "priority":
			return types.ServiceTierPriority
		case "default":
			return types.ServiceTierDefault
		}
	}
	return types.ServiceTierDefault
}

func (m *SettingsManager) GetPythonCellTimeoutMs() uint64 {
	if m.merged.pythonCellTimeoutMs != nil {
		return *m.merged.pythonCellTimeoutMs
	}
	return DefaultPythonCellTimeoutMS
}

func (m *SettingsManager) GetAgentInboxEnabled() bool {
	return m.global.agentInbox == nil || m.global.agentInbox.Enabled == nil || *m.global.agentInbox.Enabled
}

func (m *SettingsManager) GetAgentInboxReminderIntervalMs() uint64 {
	if m.global.agentInbox != nil && m.global.agentInbox.ReminderIntervalMs != nil {
		return *m.global.agentInbox.ReminderIntervalMs
	}
	return DefaultAgentInboxReminderIntervalMS
}

// GetProviderRetryPolicy returns the merged provider retry settings.
func (m *SettingsManager) GetProviderRetryPolicy() ProviderRetryPolicy {
	policy := DefaultProviderRetryPolicy
	retry := m.merged.retry
	if retry == nil {
		return policy
	}
	if retry.Enabled != nil {
		policy.Enabled = *retry.Enabled
	}
	if retry.MaxRetries != nil {
		policy.MaxRetries = uint32(min(*retry.MaxRetries, uint64(^uint32(0))))
	}
	if retry.BaseDelayMs != nil {
		policy.BaseDelayMS = *retry.BaseDelayMs
	}
	if retry.Provider != nil && retry.Provider.MaxRetryDelayMs != nil {
		policy.MaxRetryDelayMS = *retry.Provider.MaxRetryDelayMs
	}
	policy.MaxDelayMS = UnboundedBackoffMS
	return policy
}

// GetProviderFailoverPolicy returns the merged retry.failover settings.
func (m *SettingsManager) GetProviderFailoverPolicy() ProviderFailoverPolicy {
	policy := DefaultProviderFailoverPolicy
	if m.merged.retry == nil || m.merged.retry.Failover == nil {
		return policy
	}
	failover := m.merged.retry.Failover
	if failover.Enabled != nil {
		policy.Enabled = *failover.Enabled
	}
	if failover.MaxRetries != nil {
		policy.MaxRetries = uint32(min(*failover.MaxRetries, uint64(^uint32(0))))
	}
	if failover.BaseDelayMs != nil {
		policy.BaseDelayMS = *failover.BaseDelayMs
	}
	if failover.MaxDelayMs != nil {
		policy.MaxDelayMS = *failover.MaxDelayMs
	}
	return policy
}

// GetProviderParkPolicy returns the merged retry.provider.waitForUsage policy.
func (m *SettingsManager) GetProviderParkPolicy() ProviderParkPolicy {
	policy := DefaultProviderParkPolicy
	if m.merged.retry == nil || m.merged.retry.Provider == nil || m.merged.retry.Provider.WaitForUsage == nil {
		return policy
	}
	wait := m.merged.retry.Provider.WaitForUsage
	if wait.PauseUntilReset != nil {
		policy.PauseUntilReset = *wait.PauseUntilReset
	}
	if wait.MaxPauseMs != nil {
		policy.MaxPauseMS = *wait.MaxPauseMs
	}
	if wait.MaxParks != nil {
		if *wait.MaxParks > uint64(^uint32(0)) {
			policy.MaxParks = ^uint32(0)
		} else {
			policy.MaxParks = uint32(*wait.MaxParks)
		}
	}
	return policy
}

func (m *SettingsManager) GetRlmMaxDepth() *uint64 {
	if m.global.rlmMaxDepth == nil {
		return nil
	}
	depth := *m.global.rlmMaxDepth
	return &depth
}

func (m *SettingsManager) GetTransport() TransportSetting {
	if m.merged.transport != nil {
		return *m.merged.transport
	}
	return TransportAuto
}

func (m *SettingsManager) GetTelemetryEnabled() bool {
	for _, settings := range []Settings{m.global, m.project, m.runtimeOverrides} {
		if settings.telemetry != nil && settings.telemetry.Enabled != nil && !*settings.telemetry.Enabled {
			return false
		}
	}
	return true
}

func (m *SettingsManager) TelemetryEnabledSetting() *bool {
	for _, settings := range []Settings{m.global, m.project, m.runtimeOverrides} {
		if settings.telemetry != nil && settings.telemetry.Enabled != nil {
			enabled := m.GetTelemetryEnabled()
			return &enabled
		}
	}
	return nil
}

func (m *SettingsManager) GetRequestTiming() bool {
	return m.merged.requestTiming != nil && *m.merged.requestTiming
}

func (m *SettingsManager) GetSessionDir() *string {
	if m.merged.sessionDir == nil {
		return nil
	}
	directory := *m.merged.sessionDir
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	if directory == "~" {
		directory = home
	} else if strings.HasPrefix(directory, "~/") {
		directory = filepath.Join(home, filepath.FromSlash(strings.TrimPrefix(directory, "~/")))
	}
	return &directory
}

type IdleEvictionKind uint8

const (
	IdleEvictionKindMinutes IdleEvictionKind = iota
	IdleEvictionKindOff
)

type IdleEviction struct {
	Kind    IdleEvictionKind
	Minutes uint64
}

func (m *SettingsManager) GetIdleEviction() IdleEviction {
	if m.global.idleEvictionMinutes != nil {
		var text string
		if json.Unmarshal(*m.global.idleEvictionMinutes, &text) == nil && (text == "off" || text == "none") {
			return IdleEviction{Kind: IdleEvictionKindOff}
		}
		var minutes uint64
		if json.Unmarshal(*m.global.idleEvictionMinutes, &minutes) == nil && minutes > 0 {
			return IdleEviction{Kind: IdleEvictionKindMinutes, Minutes: minutes}
		}
	}
	return IdleEviction{Kind: IdleEvictionKindMinutes, Minutes: DefaultIdleEvictionMinutes}
}
