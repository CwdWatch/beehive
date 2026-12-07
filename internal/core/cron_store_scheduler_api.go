package core

// ClaimDue atomically claims every active job due at dueAt for one dispatch.
func (s *AgentCronJobStore) ClaimDue(dueAt, claimedAt uint64) ([]AgentCronDispatch, error) {
	return s.claimDue(dueAt, claimedAt)
}

// GetClaimedJob returns the active job associated with a persisted dispatch.
func (s *AgentCronJobStore) GetClaimedJob(id string) (AgentCronJob, bool) {
	job := s.getClaimedJob(id)
	if job == nil {
		return AgentCronJob{}, false
	}
	return *job, true
}

// RecordDispatchResult settles a persisted dispatch and updates its job state.
func (s *AgentCronJobStore) RecordDispatchResult(dispatchID string, result DispatchResultOptions) (*AgentCronJob, error) {
	return s.recordDispatchResult(dispatchID, result)
}

// RecoverInterruptedDispatches settles dispatches left active by a prior process.
func (s *AgentCronJobStore) RecoverInterruptedDispatches(now uint64) ([]AgentCronJob, error) {
	recovered, err := s.recoverInterruptedDispatches(now)
	if err != nil {
		return nil, err
	}
	return recovered, nil
}

// NextActiveRunAt returns the next scheduled run for an active job.
func (s *AgentCronJobStore) NextActiveRunAt() (*uint64, error) {
	return s.nextActiveRunAt()
}

// CancelSessionRlmHeartbeats cancels all RLM heartbeats owned by an active session.
func (s *AgentCronJobStore) CancelSessionRlmHeartbeats(activeSessionID string, now uint64) ([]AgentCronJob, error) {
	return s.CancelRlmHeartbeatsForSession(activeSessionID, now)
}
