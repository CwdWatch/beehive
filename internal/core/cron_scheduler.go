package core

const failureBackoffBaseMs uint64 = 120000
const failureBackoffCapMs uint64 = 3600000

// FailureBackoffMs returns the capped exponential retry delay for a job's failure streak.
func FailureBackoffMs(consecutiveFailures uint32) uint64 {
	if consecutiveFailures == 0 {
		return failureBackoffBaseMs
	}
	delay := failureBackoffBaseMs
	for i := uint32(1); i < consecutiveFailures && delay < failureBackoffCapMs; i++ {
		delay *= 2
	}
	if delay > failureBackoffCapMs {
		return failureBackoffCapMs
	}
	return delay
}
