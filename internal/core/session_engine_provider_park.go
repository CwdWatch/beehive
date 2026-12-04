package core

import (
	"encoding/json"
	"math"
	"time"

	agent "github.com/csmoke66/beehive/internal/agent"
	types "github.com/csmoke66/beehive/internal/types"
)

const (
	ProviderResumeGraceMS    uint64 = 30_000
	MaxProviderPauseMS       uint64 = 7 * 86_400_000
	ProviderQuotaParkEntry          = "provider_quota_park"
	ProviderQuotaResumeEntry        = "provider_quota_resume"
	QuotaResumeCronLabel            = "quota-resume"
	QuotaResumeMarkerText           = "<provider_quota_resumed>\nThe provider usage limit that paused this session has been reported as reset; this resume is automatic (retry.provider.waitForUsage.pauseUntilReset). Continue the interrupted task from where it stopped.\n</provider_quota_resumed>"
)

type ProviderParkPolicy struct {
	PauseUntilReset bool
	MaxPauseMS      uint64
	MaxParks        uint32
}

var DefaultProviderParkPolicy = ProviderParkPolicy{true, 86_400_000, 8}

type NoParkReason string

const (
	ParkDisabled    NoParkReason = "disabled"
	ParkBudgetSpent NoParkReason = "park_budget"
	ParkNoReset     NoParkReason = "no_reset"
)

type ProviderParkDecision struct {
	ShouldPark    bool
	ResumeAfterMS uint64
	Reason        NoParkReason
}
type ProviderParkOutcome struct{ StatusMessage string }
type PersistedQuotaPark struct {
	ResumeAtMS uint64
	ParkCount  uint32
	JobID      *string
}
type BranchParkScan struct {
	Park    *PersistedQuotaPark
	Resumed bool
}

func ProviderParkDecisionFor(parksUsed uint32, resetMS *uint64, policy ProviderParkPolicy) ProviderParkDecision {
	if !policy.PauseUntilReset {
		return ProviderParkDecision{Reason: ParkDisabled}
	}
	if parksUsed >= policy.MaxParks {
		return ProviderParkDecision{Reason: ParkBudgetSpent}
	}
	if resetMS == nil {
		return ProviderParkDecision{Reason: ParkNoReset}
	}
	maxPause := policy.MaxPauseMS
	if maxPause > MaxProviderPauseMS {
		maxPause = MaxProviderPauseMS
	}
	resume := *resetMS
	if math.MaxUint64-resume < ProviderResumeGraceMS {
		resume = math.MaxUint64
	} else {
		resume += ProviderResumeGraceMS
	}
	if resume > maxPause {
		resume = maxPause
	}
	return ProviderParkDecision{ShouldPark: true, ResumeAfterMS: resume}
}
func IsQuotaBlockFailure(message *agent.AssistantMessage) bool {
	return ProviderStreamFailureKind(message) == "rate_limit"
}
func QuotaFailureResetMS(message *agent.AssistantMessage) *uint64 {
	if message == nil {
		return nil
	}
	details := providerFailureDetails(message)
	if details == nil {
		return nil
	}
	switch value := details["retryAfterMs"].(type) {
	case float64:
		if value >= 0 {
			v := uint64(value)
			return &v
		}
	case uint64:
		v := value
		return &v
	case int:
		if value >= 0 {
			v := uint64(value)
			return &v
		}
	}
	return nil
}
func ScanQuotaParkEntries(entries []types.FileEntry) BranchParkScan {
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		if entry.Type != "custom" {
			continue
		}
		var customType string
		if json.Unmarshal(entry.Fields.Values["customType"], &customType) != nil {
			continue
		}
		if customType == ProviderQuotaResumeEntry {
			return BranchParkScan{Resumed: true}
		}
		if customType != ProviderQuotaParkEntry {
			continue
		}
		var data map[string]json.RawMessage
		if json.Unmarshal(entry.Fields.Values["data"], &data) != nil {
			return BranchParkScan{}
		}
		var resumeAt string
		var count uint64
		if json.Unmarshal(data["resumeAt"], &resumeAt) != nil || json.Unmarshal(data["parkCount"], &count) != nil || count > math.MaxUint32 {
			return BranchParkScan{}
		}
		parsed, err := time.Parse(time.RFC3339Nano, resumeAt)
		if err != nil {
			return BranchParkScan{}
		}
		var job *string
		var jobID string
		if json.Unmarshal(data["jobId"], &jobID) == nil {
			job = &jobID
		}
		return BranchParkScan{Park: &PersistedQuotaPark{uint64(parsed.UnixMilli()), uint32(count), job}}
	}
	return BranchParkScan{}
}
func QuotaParkedFinalError(abort string, resumeAtMS uint64, err string) string {
	return abort + ". Session parked until " + FormatISO(int64(resumeAtMS)) + " and will resume automatically (retry.provider.waitForUsage.pauseUntilReset): " + err
}
