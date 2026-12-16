package daemon

import (
	"context"
	"encoding/json"

	"github.com/csmoke66/beehive/internal/types"
)

var passivatedTransientFields = []string{
	"activeSessionId", "directAttachedClients", "hasActiveHeartbeat", "hasRegisteredHeartbeat",
	"hasRegisteredCronJob", "hasRunningRlmChildren", "hasBackgroundBash", "isBashRunning", "isRunningTools",
	"workerState", "workerPid",
}

// PassivatedSummary strips live worker state while preserving durable display fields.
func PassivatedSummary(summary json.RawMessage) (json.RawMessage, error) {
	var object types.JsonMap
	if err := json.Unmarshal(summary, &object); err != nil {
		return summary, err
	}
	if object.Values == nil {
		return summary, nil
	}
	var heartbeat, cron bool
	_ = json.Unmarshal(object.Values["hasRegisteredHeartbeat"], &heartbeat)
	_ = json.Unmarshal(object.Values["hasRegisteredCronJob"], &cron)
	for _, key := range passivatedTransientFields {
		delete(object.Values, key)
	}
	object.Set("activity", json.RawMessage(`"idle"`))
	object.Set("isSessionActive", json.RawMessage(`false`))
	object.Set("isStreaming", json.RawMessage(`false`))
	object.Set("isCompacting", json.RawMessage(`false`))
	object.Set("attachedClients", json.RawMessage(`0`))
	if heartbeat {
		object.Set("hasRegisteredHeartbeat", json.RawMessage(`true`))
	}
	if cron {
		object.Set("hasRegisteredCronJob", json.RawMessage(`true`))
	}
	if sessionID, ok := rawString(object.Values["sessionId"]); ok {
		encoded, _ := json.Marshal(sessionID)
		object.Set("id", encoded)
	}
	normalizeDurableModel(&object)
	encoded, err := json.Marshal(object)
	return encoded, err
}

func rawString(raw json.RawMessage) (string, bool) {
	var value *string
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return "", false
	}
	return *value, true
}

func normalizeDurableModel(object *types.JsonMap) {
	var model types.JsonMap
	if json.Unmarshal(object.Values["model"], &model) != nil || model.Values == nil {
		return
	}
	provider, ok := rawString(model.Values["provider"])
	if !ok {
		return
	}
	if _, ok := rawString(model.Values["modelId"]); ok {
		return
	}
	modelID, ok := rawString(model.Values["id"])
	if !ok {
		return
	}
	normalized := types.NewOrderedObject()
	providerRaw, _ := json.Marshal(provider)
	modelRaw, _ := json.Marshal(modelID)
	normalized.Set("provider", providerRaw)
	normalized.Set("modelId", modelRaw)
	encoded, err := json.Marshal(normalized)
	if err == nil {
		object.Set("model", encoded)
	}
}

// PassivateRosterWorker settles every row owned by a stopped worker. Ledger and
// registry reads happen outside the roster lock; the worker rows are revalidated before writes.
func (s *Supervisor) PassivateRosterWorker(ctx context.Context, workerID string, ephemeral bool) {
	s.rosterMu.Lock()
	ownedRows := s.roster.EntriesForWorker(workerID)
	owned := make([]AgentRosterEntry, 0, len(ownedRows))
	for _, row := range ownedRows {
		owned = append(owned, *row)
	}
	unownedAtStart := make([]AgentRosterEntry, 0)
	for _, row := range s.roster.Entries() {
		if row.WorkerID == nil {
			unownedAtStart = append(unownedAtStart, row)
		}
	}
	s.roster.RemoveWorkerGeneration(workerID)
	s.rosterMu.Unlock()
	rootSet := s.RosterSeedRoots(ctx)
	roots := make([]string, 0, len(rootSet))
	for root := range rootSet {
		roots = append(roots, root)
	}
	ledger, err := s.rlmSpawnLedgerFor(nil)
	anchored := make(map[string]struct{})
	if err == nil {
		var edges []RlmLedgerEdge
		edges, err = ledger.FamilyEdges(roots)
		if err == nil {
			for _, edge := range edges {
				anchored[CanonicalSessionPath(edge.Child)] = struct{}{}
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
			settle = append(settle, *row)
		}
	}
	for _, row := range settle {
		current := s.roster.Get(row.AgentID)
		if current == nil || current.WorkerID == nil || *current.WorkerID != workerID {
			continue
		}
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(row.Summary, &fields)
		_, subagent := rawString(fields["rlmChildId"])
		file, hasFile := rawString(fields["sessionFile"])
		_, isAnchored := anchored[CanonicalSessionPath(file)]
		isAnchored = hasFile && isAnchored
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
			if _, subagent := rawString(fields["rlmChildId"]); !subagent {
				continue
			}
			file, hasFile := rawString(fields["sessionFile"])
			_, isAnchored := anchored[CanonicalSessionPath(file)]
			if !hasFile || !isAnchored {
				s.roster.Delete(row.AgentID)
				removed = append(removed, row.AgentID)
			}
		}
	}
	s.rosterMu.Unlock()
	s.PushRosterUpdate(changed, removed)
}
