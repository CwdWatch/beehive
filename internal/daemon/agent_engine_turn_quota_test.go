package daemon

import (
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestQuotaParkDecisionUsesPolicyAndProviderGrace(t *testing.T) {
	reset := uint64(50_000)
	policy := core.ProviderParkPolicy{PauseUntilReset: true, MaxPauseMS: 100_000, MaxParks: 2}
	delay, ok := QuotaParkDecision(1, &reset, policy)
	if !ok || delay != time.Duration(reset+core.ProviderResumeGraceMS)*time.Millisecond {
		t.Fatalf("decision = %v, %v", delay, ok)
	}
	if _, ok := QuotaParkDecision(2, &reset, policy); ok {
		t.Fatal("park budget should decline another park")
	}
	if _, ok := QuotaParkDecision(0, nil, policy); ok {
		t.Fatal("missing reset should decline parking")
	}
}

func TestQuotaWakeLifecycleHelpers(t *testing.T) {
	now := time.UnixMilli(1_000_000)
	plan := QuotaResumePlan{ResumeAt: now, ParkCount: 2}
	next, ok := NextQuotaWake(plan, now)
	if !ok || next.WakeRetries != 1 || next.ParkCount != plan.ParkCount || !next.ResumeAt.Equal(now.Add(time.Duration(QuotaWakeRetryDelayMS)*time.Millisecond)) {
		t.Fatalf("unexpected next wake: %+v, %v", next, ok)
	}
	if _, ok := NextQuotaWake(QuotaResumePlan{WakeRetries: QuotaWakeMaxRetries}, now); ok {
		t.Fatal("wake retry limit should stop re-arming")
	}
	state := QuotaParkState{ResumeAtMS: uint64(now.Add(time.Second).UnixMilli())}
	if !QuotaParked(&state, now) || !QuotaParked(&state, now.Add(time.Second)) {
		t.Fatal("a durable park remains active until the resume path clears it")
	}
	if got := QuotaWakeDelay(state, now); got != time.Second {
		t.Fatalf("wake delay = %v, want 1s", got)
	}
	if got := QuotaWakeDelay(state, now.Add(2*time.Second)); got != 0 {
		t.Fatalf("expired wake delay = %v, want 0", got)
	}
}
