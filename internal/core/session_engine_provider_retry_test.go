package core

import "testing"

func TestProviderRetryDelayHonorsRetryAfterAndCap(t *testing.T) {
	p := ProviderRetryPolicy{Enabled: true, MaxRetries: 3, BaseDelayMS: 100, MaxRetryDelayMS: 500, MaxDelayMS: 1000}
	if got := ProviderRetryDelayFor(2, 350, true, p); got.DelayMS != 350 || got.ExceedsCap {
		t.Fatalf("delay %#v", got)
	}
	if got := ProviderRetryDelayFor(1, 501, true, p); !got.ExceedsCap || got.RetryAfterMS != 501 {
		t.Fatalf("cap %#v", got)
	}
}
