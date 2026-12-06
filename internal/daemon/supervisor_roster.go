package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"time"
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
		resident.mu.Lock()
		descriptor := resident.Descriptor
		resident.mu.Unlock()
		root := descriptor.SessionFile
		if root == "" && descriptor.CreateCommand.SessionPath != nil {
			root = *descriptor.CreateCommand.SessionPath
		}
		if root != "" {
			roots[CanonicalSessionPath(root)] = struct{}{}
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
	for _, id := range removed {
		s.roster.Delete(id)
	}
	changed := []AgentRosterEntry{entry}
	for _, id := range delta.Removed {
		if s.roster.Get(id) != nil {
			s.roster.Delete(id)
			removed = append(removed, id)
		}
	}
	s.rosterMu.Unlock()
	synced := s.syncRootIdentityFromRoster(resident)
	resident.mu.Unlock()
	if synced {
		resident.ClearIdentityQuarantine()
	}
	s.PushRosterUpdate(changed, removed)
	return responseSuccess(&commandID, typeName, nil)
}

// WriteRosterSummary is a test-support arm for direct in-memory store mutations.
func (s *Supervisor) WriteRosterSummary(summary json.RawMessage, workerID *string) *AgentRosterEntry {
	s.rosterMu.Lock()
	entry := s.roster.WriteSummary(summary, workerID, nil)
	s.rosterMu.Unlock()
	s.PushRosterUpdate([]AgentRosterEntry{entry}, nil)
	return &entry
}

// WriteRosterSummaryForResident applies an authoritative worker snapshot unless its stamp is stale.
func (s *Supervisor) WriteRosterSummaryForResident(resident *ResidentWorker, summary json.RawMessage) *AgentRosterEntry {
	resident.mu.Lock()
	instance := ""
	if resident.Descriptor.WorkerInstanceID != nil {
		instance = *resident.Descriptor.WorkerInstanceID
	}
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
	s.rosterMu.Lock()
	if !s.roster.AcceptRosterPull(resident.WorkerID, instance, sequence) {
		s.rosterMu.Unlock()
		resident.mu.Unlock()
		return nil
	}
	entry := s.roster.WriteSummary(summary, stringPointer(resident.WorkerID), nil)
	swapped := s.roster.SwappedOutRootRows(resident.WorkerID, entry)
	for _, id := range swapped {
		s.roster.Delete(id)
	}
	s.rosterMu.Unlock()
	synced := s.syncRootIdentityFromRoster(resident)
	resident.mu.Unlock()
	if synced {
		resident.ClearIdentityQuarantine()
	}
	s.PushRosterUpdate([]AgentRosterEntry{entry}, swapped)
	return &entry
}

// RefreshRosterEntry pulls the live worker summary using the internal route.
func (s *Supervisor) RefreshRosterEntry(ctx context.Context, resident *ResidentWorker) bool {
	response, err := s.routeCommandTyped(ctx, resident, "get_state", json.RawMessage(`{}`), time.Duration(RouteTimeout())*time.Millisecond, SupervisorInternal)
	if err != nil || !response.Success || response.Data == nil {
		return false
	}
	data, err := json.Marshal(response.Data)
	if err != nil {
		return false
	}
	return s.WriteRosterSummaryForResident(resident, data) != nil
}

func (s *Supervisor) writeRosterSummaryForResident(_ context.Context, resident *ResidentWorker, summary json.RawMessage) *AgentRosterEntry {
	return s.WriteRosterSummaryForResident(resident, summary)
}

// PushRosterUpdate emits only materially changed rows and removals. The publication lock spans
// diff, rebase and send to preserve subscriber order.
func (s *Supervisor) PushRosterUpdate(changed []AgentRosterEntry, removed []string) {
	s.lastPublishedRosterMu.Lock()
	defer s.lastPublishedRosterMu.Unlock()
	if s.lastPublishedRoster == nil {
		s.lastPublishedRoster = make(map[string]json.RawMessage)
	}
	kept := changed[:0]
	for _, entry := range changed {
		data, err := json.Marshal(entry)
		if err != nil {
			kept = append(kept, entry)
			continue
		}
		previous, exists := s.lastPublishedRoster[entry.AgentID]
		if !exists || !jsonValuesEqual(previous, data) {
			s.lastPublishedRoster[entry.AgentID] = data
			kept = append(kept, entry)
		}
	}
	changed = kept
	if changed == nil {
		changed = []AgentRosterEntry{}
	}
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
		s.publishOutbound(RosterSubscribers, payload)
	}
}

// PushRosterUpdateUnguarded rebases the diff baseline but always publishes seeded replay rows.
func (s *Supervisor) PushRosterUpdateUnguarded(changed []AgentRosterEntry, removed []string) {
	if len(changed) == 0 && len(removed) == 0 {
		return
	}
	if changed == nil {
		changed = []AgentRosterEntry{}
	}
	s.lastPublishedRosterMu.Lock()
	defer s.lastPublishedRosterMu.Unlock()
	if s.lastPublishedRoster == nil {
		s.lastPublishedRoster = make(map[string]json.RawMessage)
	}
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
		s.publishOutbound(RosterSubscribers, payload)
	}
}

// jsonValuesEqual follows serde_json Value equality: object key order is not semantic.
func jsonValuesEqual(a, b []byte) bool {
	decode := func(raw []byte) (any, error) {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var value any
		err := decoder.Decode(&value)
		return value, err
	}
	left, err := decode(a)
	if err != nil {
		return bytes.Equal(a, b)
	}
	right, err := decode(b)
	if err != nil {
		return bytes.Equal(a, b)
	}
	return reflect.DeepEqual(left, right)
}

// DaemonOutbound is the roster_update wire envelope.
type DaemonOutbound struct {
	Type    string   `json:"type"`
	Changed any      `json:"changed"`
	Removed []string `json:"removed,omitempty"`
}

func responseSuccess(commandID *string, typeName string, data any) DaemonResponse {
	return DaemonResponse{Type: typeName, ID: commandID, Success: true, Data: data}
}
func responseFailure(commandID *string, typeName, message string, data any) DaemonResponse {
	return DaemonResponse{Type: typeName, ID: commandID, Success: false, Data: data, Error: &message}
}
