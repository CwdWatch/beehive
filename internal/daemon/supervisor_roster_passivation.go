package daemon

import (
	"context"
	"encoding/json"
)

var passivatedTransientFields = []string{
	"activeSessionId", "directAttachedClients", "hasActiveHeartbeat", "hasRegisteredHeartbeat",
	"hasRegisteredCronJob", "hasRunningRlmChildren", "isBashRunning", "isRunningTools",
	"workerState", "workerPid",
}

// PassivatedSummary strips live worker state while preserving durable display fields.
func PassivatedSummary(summary json.RawMessage) (json.RawMessage, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(summary, &object); err != nil {
		return summary, err
	}
	if object == nil {
		return summary, nil
	}
	var heartbeat, cron bool
	_ = json.Unmarshal(object["hasRegisteredHeartbeat"], &heartbeat)
	_ = json.Unmarshal(object["hasRegisteredCronJob"], &cron)
	for _, key := range passivatedTransientFields {
		delete(object, key)
	}
	object["activity"] = json.RawMessage(`"idle"`)
	object["isSessionActive"] = json.RawMessage(`false`)
	object["isStreaming"] = json.RawMessage(`false`)
	object["isCompacting"] = json.RawMessage(`false`)
	object["attachedClients"] = json.RawMessage(`0`)
	if heartbeat {
		object["hasRegisteredHeartbeat"] = json.RawMessage(`true`)
	}
	if cron {
		object["hasRegisteredCronJob"] = json.RawMessage(`true`)
	}
	if sessionID, ok := rawString(object["sessionId"]); ok {
		encoded, _ := json.Marshal(sessionID)
		object["id"] = encoded
	}
	normalizeDurableModel(object)
	encoded, err := json.Marshal(object)
	return encoded, err
}

func rawString(raw json.RawMessage) (string, bool) {
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return "", false
	}
	return value, true
}

func normalizeDurableModel(object map[string]json.RawMessage) {
	var model map[string]json.RawMessage
	if json.Unmarshal(object["model"], &model) != nil || model == nil {
		return
	}
	provider, ok := rawString(model["provider"])
	if !ok {
		return
	}
	if _, ok := rawString(model["modelId"]); ok {
		return
	}
	modelID, ok := rawString(model["id"])
	if !ok {
		return
	}
	object["model"], _ = json.Marshal(map[string]string{"provider": provider, "modelId": modelID})
}

// PassivateRosterWorker settles every row owned by a stopped worker. Ledger and
// registry reads happen outside the roster lock; the worker rows are revalidated before writes.
func (s *Supervisor) PassivateRosterWorker(ctx context.Context, workerID string, ephemeral bool) {
	s.rosterMu.Lock()
	owned := s.roster.EntriesForWorker(workerID)
	unownedAtStart := s.roster.UnownedEntries()
	s.roster.ForgetWorkerSequences(workerID)
	s.rosterMu.Unlock()
	roots := s.RosterSeedRoots(ctx)
	ledger, err := s.rlmSpawnLedgerFor(ctx)
	anchored := make(map[string]struct{})
	if err == nil {
		edges, _, readErr := ledger.Read()
		err = readErr
		if err == nil {
			parentByChild := make(map[string]string, len(edges))
			for _, edge := range edges {
				parentByChild[canonicalSessionPath(edge.Child)] = canonicalSessionPath(edge.Parent)
			}
			for _, edge := range edges {
				if !edge.Deleted && FamilyDescendsFrom(parentByChild, canonicalSessionPath(edge.Parent), roots) {
					anchored[canonicalSessionPath(edge.Child)] = struct{}{}
				}
			}
		}
	}
	bucket, bucketOK := s.DeletedDescendantUsageBucket(ctx)
	if live := s.registry.Get(workerID); live != nil && !live.RouteState().Retired() {
		return
	}
	s.rosterMu.Lock()
	changed := make([]AgentRosterEntry, 0)
	removed := make([]string, 0)
	if bucketOK {
		changed = append(changed, s.roster.SetDeletedDescendantUsage(bucket.Ticket, bucket.Values)...)
	}
	settle := append([]AgentRosterEntry(nil), owned...)
	for _, row := range s.roster.EntriesForWorker(workerID) {
		found := false
		for _, prior := range settle {
			if prior.AgentID == row.AgentID {
				found = true
				break
			}
		}
		if !found {
			settle = append(settle, row)
		}
	}
	for _, row := range settle {
		current := s.roster.Get(row.AgentID)
		if current == nil || current.WorkerID == nil || *current.WorkerID != workerID {
			continue
		}
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(row.Summary, &fields)
		_, subagent := fields["rlmChildId"]
		file := rawStringValue(fields["sessionFile"])
		_, isAnchored := anchored[canonicalSessionPath(file)]
		if !ephemeral && (row.QueuedChild == nil || !*row.QueuedChild) && (!subagent || isAnchored) {
			summary, _ := PassivatedSummary(row.Summary)
			changed = append(changed, s.roster.WriteSummary(summary, nil, nil))
		} else {
			s.roster.Delete(row.AgentID)
			removed = append(removed, row.AgentID)
		}
	}
	if err == nil {
		for _, row := range unownedAtStart {
			current := s.roster.Get(row.AgentID)
			if current == nil || current.WorkerID != nil {
				continue
			}
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(row.Summary, &fields)
			if _, subagent := fields["rlmChildId"]; !subagent {
				continue
			}
			if _, ok := anchored[canonicalSessionPath(rawStringValue(fields["sessionFile"]))]; !ok {
				s.roster.Delete(row.AgentID)
				removed = append(removed, row.AgentID)
			}
		}
	}
	s.rosterMu.Unlock()
	s.PushRosterUpdate(changed, removed)
}
