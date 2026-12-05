package daemon

import (
	"encoding/json"
	"log"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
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

// QuotaParkCallback returns the terminal-retry hook that durably parks the session.
// Policy is supplied by the caller from the merged retry.provider.waitForUsage settings.
func (e *AgentSessionEngine) QuotaParkCallback(policy core.ProviderParkPolicy) core.ProviderParkCallback {
	return func(message *agent.AssistantMessage, abort string) *core.ProviderParkOutcome {
		if !core.IsQuotaBlockFailure(message) {
			return nil
		}
		old := e.QuotaPark()
		used := uint32(0)
		if old != nil {
			used = old.ParkCount
		}
		delay, ok := QuotaParkDecision(used, core.QuotaFailureResetMS(message), policy)
		if !ok {
			return nil
		}
		resumeAt := core.NowMillis() + uint64(delay/time.Millisecond)
		jobID, ok := e.armOneShotWakeJob(resumeAt, "quota_resume", core.QuotaResumeCronLabel, core.QuotaResumeMarkerText)
		if !ok {
			return nil
		}
		parkCount := used + 1
		data, _ := json.Marshal(map[string]any{
			"resumeAt": core.FormatISO(int64(resumeAt)), "parkCount": parkCount,
			"jobId": jobID, "provider": message.Provider,
		})
		handles := e.LiveHandles()
		if handles == nil || handles.Goal.Session == nil {
			e.cancelQuotaWake(jobID)
			return nil
		}
		if _, err := handles.Goal.Session.AppendCustomEntry(core.ProviderQuotaParkEntry, data); err != nil {
			e.cancelQuotaWake(jobID)
			log.Printf("beehive: quota park entry write failed; declining park: %v", err)
			return nil
		}
		e.SetQuotaPark(&QuotaParkState{ParkCount: parkCount, ResumeAtMS: resumeAt, JobID: &jobID})
		return &core.ProviderParkOutcome{StatusMessage: core.QuotaParkedFinalError(abort, resumeAt, quotaMessageError(message))}
	}
}

func quotaMessageError(message *agent.AssistantMessage) string {
	if message == nil || message.ErrorMessage == nil || *message.ErrorMessage == "" {
		return "unknown error"
	}
	return *message.ErrorMessage
}

func (e *AgentSessionEngine) cancelQuotaWake(jobID string) {
	if e.config.CronStore == nil || e.config.CronStore.Store == nil {
		return
	}
	jobs, err := e.config.CronStore.Store.List()
	if err != nil {
		log.Printf("failed to list quota wake jobs: %v", err)
		return
	}
	for _, job := range jobs {
		if job.ID == jobID && job.Status == core.JobStatusActive {
			if _, err := e.config.CronStore.Store.Cancel(jobID, core.NowMillis()); err != nil {
				log.Printf("failed to cancel quota wake job: %v", err)
			}
			return
		}
	}
}
