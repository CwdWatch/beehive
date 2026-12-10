package daemon

import (
	"testing"
	"time"
)

func TestQuotaWakeLifecycleHelpers(t *testing.T) {
	now := time.UnixMilli(1_000_000)
	state := QuotaParkState{ResumeAtMS: uint64(now.Add(time.Second).UnixMilli())}
	if !QuotaParked(&state, now) || !QuotaParked(&state, now.Add(time.Second)) {
		t.Fatal("a durable park remains active until the resume path clears it")
	}
}
