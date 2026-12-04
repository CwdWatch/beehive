package daemon

import "fmt"

const QueueModeAll = "all"
const QueueModeOneAtATime = "one-at-a-time"

type ServiceTier string

const (
	TierAuto     ServiceTier = "auto"
	TierDefault  ServiceTier = "default"
	TierFlex     ServiceTier = "flex"
	TierScale    ServiceTier = "scale"
	TierPriority ServiceTier = "priority"
)

type Transport string

const (
	TransportSSE       Transport = "sse"
	TransportWebSocket Transport = "websocket"
)

// ServiceTierWireName returns the serde-compatible tier value.
func ServiceTierWireName(tier ServiceTier) string { return string(tier) }

// EffectiveServiceTier degrades unsupported explicit preferences to default; unset remains unset.
func EffectiveServiceTier(tier *ServiceTier, supports func(ServiceTier) bool) *ServiceTier {
	if tier == nil || *tier == TierDefault {
		return tier
	}
	if supports != nil && supports(*tier) {
		return tier
	}
	fallback := TierDefault
	return &fallback
}

// ValidateQueueMode enforces the two persisted follow-up queue modes.
func ValidateQueueMode(mode string) error {
	if mode != QueueModeAll && mode != QueueModeOneAtATime {
		return fmt.Errorf("invalid queue mode: %s", mode)
	}
	return nil
}
