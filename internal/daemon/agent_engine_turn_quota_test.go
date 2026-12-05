package daemon

import (
	"testing"
	"time"
)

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
	if !QuotaParked(&state, now) || QuotaParked(&state, now.Add(time.Second)) {
		t.Fatal("parked state must only block before its resume time")
	}
	if got := QuotaWakeDelay(state, now); got != time.Second {
		t.Fatalf("wake delay = %v, want 1s", got)
	}
	if got := QuotaWakeDelay(state, now.Add(2*time.Second)); got != 0 {
		t.Fatalf("expired wake delay = %v, want 0", got)
	}
}
