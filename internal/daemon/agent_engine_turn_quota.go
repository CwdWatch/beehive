package daemon

import (
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

// QuotaResumePlan schedules one durable wake for a provider quota reset.
type QuotaResumePlan struct {
	ResumeAt    time.Time
	WakeRetries uint32
	ParkCount   uint32
}

// NextQuotaWake bounds inactive wake retries and advances to the next delay.
func NextQuotaWake(plan QuotaResumePlan, now time.Time) (QuotaResumePlan, bool) {
	if plan.WakeRetries >= QuotaWakeMaxRetries {
		return plan, false
	}
	plan.WakeRetries++
	plan.ResumeAt = now.Add(time.Duration(QuotaWakeRetryDelayMS) * time.Millisecond)
	return plan, true
}

// QuotaParked reports whether a provider reset currently blocks model calls.
func QuotaParked(state *QuotaParkState, now time.Time) bool {
	return state != nil && now.UnixMilli() < int64(state.ResumeAtMS)
}

// QuotaWakeDelay returns the remaining duration, clamped at zero.
func QuotaWakeDelay(state QuotaParkState, now time.Time) time.Duration {
	d := time.UnixMilli(int64(state.ResumeAtMS)).Sub(now)
	if d < 0 {
		return 0
	}
	return d
}

// QuotaParkDecision applies the provider wait-for-usage policy to a reported reset.
// The returned delay is relative to the current time and includes the provider reset grace.
func QuotaParkDecision(parksUsed uint32, resetAtMS *uint64, policy core.ProviderParkPolicy) (time.Duration, bool) {
	decision := core.ProviderParkDecisionFor(parksUsed, resetAtMS, policy)
	if !decision.ShouldPark {
		return 0, false
	}
	return time.Duration(decision.ResumeAfterMS) * time.Millisecond, true
}
