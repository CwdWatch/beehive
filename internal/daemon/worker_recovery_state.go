package daemon

func recoverQueueSuspension(journal *WorkerRecoveryJournal, active, sessionID string, legacy bool) bool {
	if journal == nil {
		return legacy
	}
	var best *WorkerRecoveryRecord
	for _, record := range journal.GetLatest() {
		if record.QueueSuspended == nil {
			continue
		}
		if record.ActiveSessionID == active && record.SessionID == sessionID {
			return *record.QueueSuspended
		}
		if record.SessionID == sessionID && (best == nil || valueOr(record.RecordedAt, "") > valueOr(best.RecordedAt, "")) {
			copy := record
			best = &copy
		}
	}
	if best != nil {
		return *best.QueueSuspended
	}
	return legacy
}
