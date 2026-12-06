package daemon

import (
	"context"
	"encoding/json"
	"fmt"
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
func QuotaParked(state *QuotaParkState, _ time.Time) bool {
	return state != nil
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
		errorMessage := quotaMessageError(message)
		existing := e.QuotaPark()
		now := core.NowMillis()
		if existing != nil && existing.ResumeAtMS > now {
			jobID := existing.JobID
			if jobID == nil || !e.QuotaWakeActive(*jobID) {
				rebuilt, ok := e.armOneShotWakeJob(existing.ResumeAtMS, "quota_resume", core.QuotaResumeCronLabel, core.QuotaResumeMarkerText)
				if !ok {
					return nil
				}
				jobID = &rebuilt
				if existing.JobID == nil || *existing.JobID != rebuilt {
					existing.JobID = jobID
					e.SetQuotaPark(existing)
					provider := message.Provider
					if err := e.appendQuotaParkEntry(existing.ResumeAtMS, existing.ParkCount, jobID, &provider); err != nil {
						log.Printf("beehive: quota park wake-rebuild entry write failed: %v", err)
					}
				}
			}
			return &core.ProviderParkOutcome{StatusMessage: quotaParkedStatus(existing.ResumeAtMS, errorMessage)}
		}

		parksUsed := uint32(0)
		if existing != nil {
			parksUsed = existing.ParkCount
		}
		resetAt := core.QuotaFailureResetMS(message)
		decision := core.ProviderParkDecisionFor(parksUsed, resetAt, policy)
		if decision.Reason == core.ParkNoReset {
			if existing == nil || existing.ResumeAtMS > now {
				return nil
			}
			return e.recoverQuotaParkWake(*existing, errorMessage)
		}
		if !decision.ShouldPark {
			if existing != nil && existing.ResumeAtMS <= now {
				if existing.JobID != nil {
					e.cancelQuotaWake(*existing.JobID)
				}
				e.SetQuotaPark(nil)
			}
			return nil
		}

		resumeAt := addQuotaMillis(now, decision.ResumeAfterMS)
		if existing != nil && existing.JobID != nil {
			e.cancelQuotaWake(*existing.JobID)
		}
		jobID, ok := e.armOneShotWakeJob(resumeAt, "quota_resume", core.QuotaResumeCronLabel, core.QuotaResumeMarkerText)
		if !ok {
			return nil
		}
		parkCount := parksUsed + 1
		provider := message.Provider
		if err := e.appendQuotaParkEntry(resumeAt, parkCount, &jobID, &provider); err != nil {
			e.cancelQuotaWake(jobID)
			log.Printf("beehive: quota park entry write failed; declining park: %v", err)
			return nil
		}
		wakeRetries := uint32(0)
		if existing != nil {
			wakeRetries = existing.WakeRetries
		}
		e.SetQuotaPark(&QuotaParkState{ParkCount: parkCount, ResumeAtMS: resumeAt, JobID: &jobID, WakeRetries: wakeRetries})
		return &core.ProviderParkOutcome{StatusMessage: core.QuotaParkedFinalError(abort, resumeAt, errorMessage)}
	}
}

func quotaParkedStatus(resumeAt uint64, errorMessage string) string {
	return fmt.Sprintf("Session is parked until %s waiting for the provider usage reset; this turn ended without a retry: %s", core.FormatISO(int64(resumeAt)), errorMessage)
}

func (e *AgentSessionEngine) recoverQuotaParkWake(park QuotaParkState, errorMessage string) *core.ProviderParkOutcome {
	retries := park.WakeRetries + 1
	if retries > QuotaWakeMaxRetries {
		if park.JobID != nil {
			e.cancelQuotaWake(*park.JobID)
		}
		e.appendQuotaResumeEntry("wake-error")
		e.SetQuotaPark(nil)
		return nil
	}
	resumeAt := addQuotaMillis(core.NowMillis(), QuotaWakeRetryDelayMS)
	jobID, ok := e.armOneShotWakeJob(resumeAt, "quota_resume", core.QuotaResumeCronLabel, core.QuotaResumeMarkerText)
	if !ok {
		return nil
	}
	if err := e.appendQuotaParkEntry(resumeAt, park.ParkCount, &jobID, nil); err != nil {
		e.cancelQuotaWake(jobID)
		log.Printf("beehive: quota park entry write failed, the re-armed wake is dropped: %v", err)
		e.SetQuotaPark(nil)
		return nil
	}
	e.SetQuotaPark(&QuotaParkState{ParkCount: park.ParkCount, ResumeAtMS: resumeAt, JobID: &jobID, WakeRetries: retries})
	return &core.ProviderParkOutcome{StatusMessage: quotaParkedStatus(resumeAt, errorMessage)}
}

func addQuotaMillis(now, delay uint64) uint64 {
	if ^uint64(0)-now < delay {
		return ^uint64(0)
	}
	return now + delay
}
func quotaMessageError(message *agent.AssistantMessage) string {
	if message == nil || message.ErrorMessage == nil || *message.ErrorMessage == "" {
		return "unknown error"
	}
	return *message.ErrorMessage
}

func (e *AgentSessionEngine) quotaSessionManager() *core.SessionManager {
	handles := e.LiveHandles()
	if handles == nil || handles.Session == nil || handles.Session.Session == nil {
		return nil
	}
	return handles.Session.Session.Session
}

func (e *AgentSessionEngine) appendQuotaParkEntry(resumeAt uint64, parkCount uint32, jobID, provider *string) error {
	manager := e.quotaSessionManager()
	if manager == nil {
		return nil
	}
	data, err := json.Marshal(map[string]any{
		"resumeAt": core.FormatISO(int64(resumeAt)), "parkCount": parkCount,
		"jobId": jobID, "provider": provider,
	})
	if err != nil {
		return err
	}
	return e.appendQuotaEntry(manager, core.ProviderQuotaParkEntry, data)
}

func (e *AgentSessionEngine) appendQuotaResumeEntry(outcome string) {
	manager := e.quotaSessionManager()
	if manager == nil {
		return
	}
	data, _ := json.Marshal(map[string]string{"outcome": outcome})
	if err := e.appendQuotaEntry(manager, core.ProviderQuotaResumeEntry, data); err != nil {
		log.Printf("beehive: quota resume entry write failed (outcome %s): %v", outcome, err)
	}
}

// appendQuotaEntry uses the worker's writer, then updates the engine's in-memory view.
func (e *AgentSessionEngine) appendQuotaEntry(manager *core.SessionManager, kind string, data json.RawMessage) error {
	if path := manager.SessionFile(); path != "" {
		if persist := e.WorkerCallbacks().PersistQuotaEntry; persist != nil {
			if err := persist(path, kind, data); err != nil {
				return err
			}
		}
	}
	_, err := manager.AppendCustomEntry(kind, data)
	return err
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

// quotaParkSession persists quota state in the currently adopted session manager.
type quotaParkSession struct {
	manager *core.SessionManager
	engine  *AgentSessionEngine
}

func (p quotaParkSession) LatestQuotaPark(context.Context) (*QuotaParkState, error) {
	park := p.manager.LatestQuotaPark()
	if park == nil {
		return nil, nil
	}
	return &QuotaParkState{ParkCount: park.ParkCount, ResumeAtMS: park.ResumeAtMS, JobID: park.JobID}, nil
}

func (p quotaParkSession) UpdateQuotaParkJob(_ context.Context, resumeAt uint64, count uint32, jobID *string) error {
	data, err := json.Marshal(map[string]any{"resumeAt": core.FormatISO(int64(resumeAt)), "parkCount": count, "jobId": jobID})
	if err != nil {
		return err
	}
	return p.engine.appendQuotaEntry(p.manager, core.ProviderQuotaParkEntry, data)
}

func (e *AgentSessionEngine) QuotaWakeActive(jobID string) bool {
	return e.quotaWakeStatus(jobID, true)
}

func (e *AgentSessionEngine) QuotaWakeExists(jobID string) bool {
	return e.quotaWakeStatus(jobID, false)
}

func (e *AgentSessionEngine) quotaWakeStatus(jobID string, activeOnly bool) bool {
	if e.config.CronStore == nil || e.config.CronStore.Store == nil {
		return false
	}
	jobs, err := e.config.CronStore.Store.List()
	if err != nil {
		return false
	}
	for _, job := range jobs {
		if job.ID == jobID && (!activeOnly || job.Status == core.JobStatusActive) {
			return true
		}
	}
	return false
}

func (e *AgentSessionEngine) CreateQuotaWake(_ context.Context, resumeAt uint64) (string, error) {
	jobID, ok := e.armOneShotWakeJob(resumeAt, "quota_resume", core.QuotaResumeCronLabel, core.QuotaResumeMarkerText)
	if !ok {
		return "", fmt.Errorf("could not arm quota resume wake")
	}
	return jobID, nil
}

// RestoreQuotaParkAfterAdoption restores a future durable park and its one-shot wake.
func (e *AgentSessionEngine) RestoreQuotaParkAfterAdoption(ctx context.Context) error {
	manager := e.quotaSessionManager()
	if manager == nil {
		return nil
	}
	return e.RestoreQuotaPark(ctx, quotaParkSession{manager: manager, engine: e}, e)
}

// ResumeQuotaParkAfterModelCall clears a recovered park. The returned marker is
// non-empty only for an early success; callers should enqueue it as a continuation.
func (e *AgentSessionEngine) ResumeQuotaParkAfterModelCall(wakeProbe bool) string {
	park := e.QuotaPark()
	if park == nil {
		return ""
	}
	e.SetQuotaPark(nil)
	if park.JobID != nil {
		e.cancelQuotaWake(*park.JobID)
	}
	outcome := "early"
	if wakeProbe {
		outcome = "wake"
	}
	e.appendQuotaResumeEntry(outcome)
	if wakeProbe {
		return ""
	}
	return core.QuotaResumeMarkerText
}

// resumeQuotaParkForPrompt schedules the marker only for early success, not a wake probe.
func (e *AgentSessionEngine) resumeQuotaParkForPrompt(prompt string) {
	marker := e.ResumeQuotaParkAfterModelCall(prompt == core.QuotaResumeMarkerText)
	if marker == "" {
		return
	}
	if admit := e.WorkerCallbacks().GoalAdmission; admit != nil {
		admit(GoalTurnEndWork{Text: marker, Request: PromptRequest{Message: marker, Source: "user"}})
	}
}

// CurrentQuotaParkPolicy resolves the live merged wait-for-usage settings.
func (e *AgentSessionEngine) CurrentQuotaParkPolicy() core.ProviderParkPolicy {
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(e.lifecycle.CWD(), e.config.AgentDir))
	return settings.GetProviderParkPolicy()
}
