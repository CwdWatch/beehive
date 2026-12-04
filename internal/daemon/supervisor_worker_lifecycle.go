package daemon

// RecoveryJournalOwnerIsGone applies the journal-owner proof used before retiring
// a recovery journal. Unknown liveness is never treated as proof of death.
func RecoveryJournalOwnerIsGone(processAlive *bool, expectedStartID, currentStartID *string) bool {
	if processAlive == nil {
		return false
	}
	if !*processAlive {
		return true
	}
	return expectedStartID != nil && currentStartID != nil && *expectedStartID != *currentStartID
}

// WorkerProcessIdentityGone reports whether a known PID is dead or has been
// reused by a different process. PID zero and out-of-range identities prove nothing.
func WorkerProcessIdentityGone(pid uint64, processAlive *bool, expectedStartID, currentStartID *string) bool {
	if pid == 0 || pid > uint64(^uint32(0)) {
		return false
	}
	return RecoveryJournalOwnerIsGone(processAlive, expectedStartID, currentStartID)
}
