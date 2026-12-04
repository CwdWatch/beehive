package daemon

// AgentRoster tracks the newest summary sequence per current worker generation.
type AgentRoster struct{ watermarks map[string]deltaWatermark }
type deltaWatermark struct {
	instance string
	sequence uint64
}

func NewAgentRoster() *AgentRoster { return &AgentRoster{watermarks: map[string]deltaWatermark{}} }

// NoteWorkerGeneration resets ordering when a worker process is replaced.
func (r *AgentRoster) NoteWorkerGeneration(workerID, instance string) {
	r.watermarks[workerID] = deltaWatermark{instance: instance}
}

// RemoveWorkerGeneration drops the worker's bounded sequence slot.
func (r *AgentRoster) RemoveWorkerGeneration(workerID string) { delete(r.watermarks, workerID) }

// AcceptDeltaSequence rejects stale or predecessor-generation pushed snapshots.
func (r *AgentRoster) AcceptDeltaSequence(workerID, instance string, sequence uint64) bool {
	slot, ok := r.watermarks[workerID]
	if sequence == 0 {
		return !ok || slot.instance == instance
	}
	if ok {
		if slot.instance != instance || sequence <= slot.sequence {
			return false
		}
		slot.sequence = sequence
		r.watermarks[workerID] = slot
		return true
	}
	r.watermarks[workerID] = deltaWatermark{instance: instance, sequence: sequence}
	return true
}

// AcceptRosterPull rejects authoritative snapshots older than the applied sequence.
func (r *AgentRoster) AcceptRosterPull(workerID, instance string, counter *uint64) bool {
	if counter == nil {
		return true
	}
	slot, ok := r.watermarks[workerID]
	if ok {
		if slot.instance != instance || *counter < slot.sequence {
			return false
		}
		slot.sequence = *counter
		r.watermarks[workerID] = slot
		return true
	}
	r.watermarks[workerID] = deltaWatermark{instance: instance, sequence: *counter}
	return true
}
