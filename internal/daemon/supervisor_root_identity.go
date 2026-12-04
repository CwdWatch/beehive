package daemon

// IdentityPendingApplies reports whether a pending identity move is newer than
// the durable descriptor timestamp. Equality is obsolete, matching the boot repair gate.
func IdentityPendingApplies(descriptorUpdatedAt, movedAt string) bool {
	return descriptorUpdatedAt < movedAt
}

// ReconciliationDelay returns the capped exponential retry delay for identity repair.
func ReconciliationDelay(attempt uint32) uint64 {
	delay := uint64(250)
	for i := uint32(0); i < attempt && delay < 5000; i++ {
		delay *= 2
	}
	if delay > 5000 {
		return 5000
	}
	return delay
}
