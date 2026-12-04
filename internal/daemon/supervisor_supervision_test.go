package daemon

import "testing"

func TestRecordWorkerFailureResetsStableWorkerAndCapsCrashLoop(t *testing.T) {
	stable := RecordWorkerFailure(4, 1_000, 31_000, "")
	if stable.Consecutive != 1 || stable.GiveUp || stable.BackoffMS != BaseRestartBackoffMS {
		t.Fatalf("stable failure: %+v", stable)
	}
	fast := RecordWorkerFailure(MaxConsecutiveFailures, 40_000, 40_001, "")
	if fast.Consecutive != MaxConsecutiveFailures+1 || !fast.GiveUp || fast.BackoffMS != MaxRestartBackoffMS {
		t.Fatalf("crash loop: %+v", fast)
	}
}
