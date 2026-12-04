package core

type ProviderFailoverPolicy struct {
	Enabled     bool
	MaxRetries  uint32
	BaseDelayMS uint64
	MaxDelayMS  uint64
}

var DefaultProviderFailoverPolicy = ProviderFailoverPolicy{Enabled: true, MaxRetries: 3, BaseDelayMS: 1000, MaxDelayMS: 30000}

const MaxTotalProviderRetries uint32 = 8

// FailoverRetryDelay applies the per-provider failover schedule and Retry-After cap.
func FailoverRetryDelay(attempt uint32, retryAfterMS uint64, hasRetryAfter bool, p ProviderFailoverPolicy, serverWaitCapMS uint64) ProviderRetryDelay {
	return ProviderRetryDelayFor(attempt, retryAfterMS, hasRetryAfter, ProviderRetryPolicy{Enabled: true, MaxRetries: p.MaxRetries, BaseDelayMS: p.BaseDelayMS, MaxRetryDelayMS: serverWaitCapMS, MaxDelayMS: p.MaxDelayMS})
}
