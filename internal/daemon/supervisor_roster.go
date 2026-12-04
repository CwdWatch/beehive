package daemon

import (
	"bytes"
	"context"
	"encoding/json"
)

// WorkerRosterDelta is a worker's ordered roster mutation frame. A missing sequence
// represents a legacy unsequenced update; zero is a real sequence value.
type WorkerRosterDelta struct {
	WorkerToken      string          `json:"workerToken"`
	Summary          json.RawMessage `json:"summary"`
	Removed          []string        `json:"removed"`
	Sequence         *uint64         `json:"sequence"`
	WorkerInstanceID *string         `json:"workerInstanceId"`
}

// HandleRosterSubscribe returns an in-memory snapshot. Seed tasks are drained first so
// their pushed rows cannot overtake the snapshot response.
func (s *Supervisor) HandleRosterSubscribe(commandID, typeName string) DaemonResponse {
	s.pendingRegistrationSeedsMu.Lock()
	pending := s.pendingRegistrationSeeds
	s.pendingRegistrationSeeds = nil
	s.pendingRegistrationSeedsMu.Unlock()
	for _, task := range pending {
		<-task.Done
	}
	s.rosterMu.Lock()
	entries := s.roster.Entries()
	s.rosterMu.Unlock()
	return responseSuccess(&commandID, typeName, map[string]any{"roster": entries})
}

func (s *Supervisor) HandleRosterUnsubscribe(commandID, typeName string) DaemonResponse {
	return responseSuccess(&commandID, typeName, nil)
}

// RosterSeedRoots returns canonical session paths for resident roots.
func (s *Supervisor) RosterSeedRoots(ctx context.Context) map[string]struct{} {
	roots := make(map[string]struct{})
	for _, resident := range s.registry.List() {
		descriptor := resident.Descriptor()
		root := descriptor.SessionFile
		if root == "" {
			root = descriptor.CreateCommand.SessionPath
		}
		if root != "" {
			roots[canonicalSessionPath(root)] = struct{}{}
		}
	}
	return roots
}

// HandleWorkerRosterDelta authenticates, sequence-gates, writes and publishes one delta.
func (s *Supervisor) HandleWorkerRosterDelta(ctx context.Context, commandID, typeName string, delta WorkerRosterDelta) DaemonResponse {
	resident := s.registry.FindByToken(delta.WorkerToken)
	if resident == nil {
		return responseFailure(&commandID, typeName, "Worker authentication failed", nil)
	}
	resident.mu.Lock()
	s.rosterMu.Lock()
	instance := ""
	if delta.WorkerInstanceID != nil {
		instance = *delta.WorkerInstanceID
	}
	sequence := uint64(0)
	if delta.Sequence != nil {
		sequence = *delta.Sequence
	}
	if !s.roster.AcceptDeltaSequence(resident.WorkerID, instance, sequence) {
		s.rosterMu.Unlock()
		resident.mu.Unlock()
		return responseSuccess(&commandID, typeName, nil)
	}
	entry := s.roster.WriteSummary(delta.Summary, stringPointer(resident.WorkerID), nil)
	removed := s.roster.SwappedOutRootRows(resident.WorkerID, entry)
	changed := []AgentRosterEntry{entry}
	for _, id := range delta.Removed {
		if s.roster.Get(id) != nil {
			s.roster.Delete(id)
			removed = append(removed, id)
		}
	}
	s.rosterMu.Unlock()
	if s.syncRootIdentityFromRoster(resident) {
		resident.ClearIdentityQuarantine()
	}
	resident.mu.Unlock()
	s.PushRosterUpdate(changed, removed)
	return responseSuccess(&commandID, typeName, nil)
}

// WriteRosterSummaryForResident applies an authoritative worker snapshot unless its stamp is stale.
func (s *Supervisor) WriteRosterSummaryForResident(resident *ResidentWorker, summary json.RawMessage) *AgentRosterEntry {
	instance := resident.Descriptor().WorkerInstanceID
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(summary, &fields)
	if stamped, ok := fields["workerInstanceId"]; ok {
		var value string
		if json.Unmarshal(stamped, &value) == nil && value != "" {
			instance = value
		}
	}
	var sequence *uint64
	if stamped, ok := fields["rosterDeltaSequence"]; ok {
		var n uint64
		if json.Unmarshal(stamped, &n) == nil {
			sequence = &n
		}
	}
	resident.mu.Lock()
	defer resident.mu.Unlock()
	s.rosterMu.Lock()
	if !s.roster.AcceptRosterPull(resident.WorkerID, instance, sequence) {
		s.rosterMu.Unlock()
		return nil
	}
	entry := s.roster.WriteSummary(summary, stringPointer(resident.WorkerID), nil)
	swapped := s.roster.SwappedOutRootRows(resident.WorkerID, entry)
	for _, id := range swapped {
		s.roster.Delete(id)
	}
	s.rosterMu.Unlock()
	if s.syncRootIdentityFromRoster(resident) {
		resident.ClearIdentityQuarantine()
	}
	s.PushRosterUpdate([]AgentRosterEntry{entry}, swapped)
	return &entry
}

// RefreshRosterEntry pulls the live worker summary using the internal route.
func (s *Supervisor) RefreshRosterEntry(ctx context.Context, resident *ResidentWorker) bool {
	response, err := s.routeCommandTyped(ctx, resident, "get_state", json.RawMessage(`{}`), RouteTimeout, SupervisorInternal)
	if err != nil || !response.Success || len(response.Data) == 0 {
		return false
	}
	return s.WriteRosterSummaryForResident(resident, response.Data) != nil
}

// PushRosterUpdate emits only materially changed rows and removals. The publication lock spans
// diff, rebase and send to preserve subscriber order.
func (s *Supervisor) PushRosterUpdate(changed []AgentRosterEntry, removed []string) {
	s.lastPublishedRosterMu.Lock()
	defer s.lastPublishedRosterMu.Unlock()
	kept := changed[:0]
	for _, entry := range changed {
		data, err := json.Marshal(entry)
		if err != nil {
			kept = append(kept, entry)
			continue
		}
		previous, exists := s.lastPublishedRoster[entry.AgentID]
		if !exists || !bytes.Equal(previous, data) {
			s.lastPublishedRoster[entry.AgentID] = data
			kept = append(kept, entry)
		}
	}
	changed = kept
	gone := removed[:0]
	for _, id := range removed {
		if _, ok := s.lastPublishedRoster[id]; ok {
			delete(s.lastPublishedRoster, id)
			gone = append(gone, id)
		}
	}
	if len(changed) == 0 && len(gone) == 0 {
		return
	}
	payload, err := json.Marshal(DaemonOutbound{Type: "roster_update", Changed: changed, Removed: gone})
	if err == nil {
		s.events.Send(RosterSubscribers, payload)
	}
}

// PushRosterUpdateUnguarded rebases the diff baseline but always publishes seeded replay rows.
func (s *Supervisor) PushRosterUpdateUnguarded(changed []AgentRosterEntry, removed []string) {
	if len(changed) == 0 && len(removed) == 0 {
		return
	}
	s.lastPublishedRosterMu.Lock()
	defer s.lastPublishedRosterMu.Unlock()
	for _, entry := range changed {
		if data, err := json.Marshal(entry); err == nil {
			s.lastPublishedRoster[entry.AgentID] = data
		}
	}
	for _, id := range removed {
		delete(s.lastPublishedRoster, id)
	}
	payload, err := json.Marshal(DaemonOutbound{Type: "roster_update", Changed: changed, Removed: removed})
	if err == nil {
		s.events.Send(RosterSubscribers, payload)
	}
}
