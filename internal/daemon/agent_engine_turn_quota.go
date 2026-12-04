package daemon

import "time"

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
