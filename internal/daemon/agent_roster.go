package daemon

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/types"
)

// AgentRosterEntry is the daemon-facing wire summary maintained by AgentRoster.
type AgentRosterEntry = types.AgentRosterEntry

// AgentRoster owns worker summaries, their convergent indexes, and delta watermarks.
type AgentRoster struct {
	entries                               map[string]*types.AgentRosterEntry
	agentIDByActiveSessionID              map[string]string
	agentIDBySessionFile                  map[string]string
	deletedDescendantUsage                map[string]SessionUsageSummary
	bucketFoldTicket, bucketAppliedTicket uint64
	watermarks                            map[string]deltaWatermark
}
type deltaWatermark struct {
	instance string
	sequence uint64
}

func NewAgentRoster() *AgentRoster {
	return &AgentRoster{entries: map[string]*types.AgentRosterEntry{}, agentIDByActiveSessionID: map[string]string{}, agentIDBySessionFile: map[string]string{}, deletedDescendantUsage: map[string]SessionUsageSummary{}, watermarks: map[string]deltaWatermark{}}
}

// NoteWorkerGeneration resets ordering when a worker process is replaced.
func (r *AgentRoster) NoteWorkerGeneration(workerID, instance string) {
	if current, ok := r.watermarks[workerID]; ok && current.instance == instance {
		return
	}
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

func (r *AgentRoster) WriteSummary(raw json.RawMessage, workerID, statusLabel *string) types.AgentRosterEntry {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	queued := false
	_ = json.Unmarshal(fields["queuedChild"], &queued)
	var queuedPtr *bool
	if queued {
		value := true
		queuedPtr = &value
	}
	return r.store(raw, queuedPtr, nil, workerID, statusLabel)
}
func (r *AgentRoster) WriteSeeded(raw json.RawMessage, seededCwd bool) types.AgentRosterEntry {
	var seeded *bool
	if seededCwd {
		value := true
		seeded = &value
	}
	return r.store(raw, nil, seeded, nil, nil)
}
func (r *AgentRoster) store(raw json.RawMessage, queued, seeded *bool, workerID, statusLabel *string) types.AgentRosterEntry {
	queuedValue := queued != nil && *queued
	agentID := types.RosterAgentIDForSummary(raw)
	file := summaryString(raw, "sessionFile")
	if file != "" {
		file = canonicalRosterPath(file)
	} else {
		file = ""
	}
	storedSummary := append(json.RawMessage(nil), raw...)
	if file != "" {
		storedSummary = attachDeletedDescendantUsage(storedSummary, r.deletedDescendantUsage[file])
	}
	entry := &types.AgentRosterEntry{AgentID: agentID, QueuedChild: queued, SeededCwd: seeded, Status: types.ClassifySummaryValue(storedSummary, queuedValue), WorkerID: workerID, Summary: types.SlimRosterSummary(storedSummary)}
	if queuedValue {
		label := "queued"
		entry.StatusLabel = &label
	} else if statusLabel != nil {
		label := *statusLabel
		entry.StatusLabel = &label
	}
	if previous := r.entries[agentID]; previous != nil {
		r.dropIndexes(previous)
	}
	if file != "" {
		if owner := r.agentIDBySessionFile[file]; owner != "" && owner != agentID {
			r.delete(owner)
		}
		r.agentIDBySessionFile[file] = agentID
	}
	if active := summaryString(entry.Summary, "activeSessionId"); active != "" {
		r.agentIDByActiveSessionID[active] = agentID
	}
	r.entries[agentID] = entry
	return cloneRosterEntry(entry)
}
func (r *AgentRoster) BeginBucketFold() uint64 { r.bucketFoldTicket++; return r.bucketFoldTicket }
func (r *AgentRoster) SetDeletedDescendantUsage(ticket uint64, bucket map[string]SessionUsageSummary) []types.AgentRosterEntry {
	if ticket < r.bucketAppliedTicket {
		return nil
	}
	r.bucketAppliedTicket = ticket
	r.deletedDescendantUsage = bucket
	changed := []types.AgentRosterEntry{}
	for file, agentID := range r.agentIDBySessionFile {
		entry := r.entries[agentID]
		if entry == nil {
			continue
		}
		summary := attachDeletedDescendantUsage(entry.Summary, bucket[file])
		if string(summary) != string(entry.Summary) {
			entry.Summary = types.SlimRosterSummary(summary)
			changed = append(changed, cloneRosterEntry(entry))
		}
	}
	return changed
}
func (r *AgentRoster) Delete(agentID string) { r.delete(agentID) }
func (r *AgentRoster) delete(agentID string) {
	entry := r.entries[agentID]
	if entry == nil {
		return
	}
	delete(r.entries, agentID)
	r.dropIndexes(entry)
}
func (r *AgentRoster) Get(agentID string) *types.AgentRosterEntry {
	if entry := r.entries[agentID]; entry != nil {
		copy := cloneRosterEntry(entry)
		return &copy
	}
	return nil
}
func (r *AgentRoster) HasSessionFile(file string) bool {
	return r.agentIDBySessionFile[canonicalRosterPath(file)] != ""
}
func (r *AgentRoster) BySessionFile(file string) *types.AgentRosterEntry {
	if id := r.agentIDBySessionFile[canonicalRosterPath(file)]; id != "" {
		return r.Get(id)
	}
	return nil
}
func (r *AgentRoster) ByActiveSessionID(active string) *types.AgentRosterEntry {
	if id := r.agentIDByActiveSessionID[active]; id != "" {
		return r.Get(id)
	}
	return nil
}
func (r *AgentRoster) EntriesForWorker(workerID string) []*types.AgentRosterEntry {
	out := []*types.AgentRosterEntry{}
	for _, entry := range r.entries {
		if entry.WorkerID != nil && *entry.WorkerID == workerID {
			out = append(out, entry)
		}
	}
	return out
}
func (r *AgentRoster) SwappedOutRootRows(workerID string, fresh types.AgentRosterEntry) []string {
	active := summaryString(fresh.Summary, "activeSessionId")
	if active == "" {
		return nil
	}
	out := []string{}
	for _, entry := range r.EntriesForWorker(workerID) {
		if entry.AgentID != fresh.AgentID && summaryString(entry.Summary, "activeSessionId") == active {
			out = append(out, entry.AgentID)
		}
	}
	return out
}
func (r *AgentRoster) Entries() []types.AgentRosterEntry {
	out := make([]types.AgentRosterEntry, 0, len(r.entries))
	for _, entry := range r.entries {
		out = append(out, cloneRosterEntry(entry))
	}
	return out
}
func (r *AgentRoster) dropIndexes(entry *types.AgentRosterEntry) {
	active := summaryString(entry.Summary, "activeSessionId")
	if active != "" && r.agentIDByActiveSessionID[active] == entry.AgentID {
		delete(r.agentIDByActiveSessionID, active)
	}
	file := summaryString(entry.Summary, "sessionFile")
	if file != "" {
		file = canonicalRosterPath(file)
		if r.agentIDBySessionFile[file] == entry.AgentID {
			delete(r.agentIDBySessionFile, file)
		}
	}
}
func canonicalRosterPath(path string) string { return CanonicalSessionPath(path) }
func summaryString(raw json.RawMessage, key string) string {
	var values map[string]json.RawMessage
	if json.Unmarshal(raw, &values) != nil {
		return ""
	}
	var value string
	_ = json.Unmarshal(values[key], &value)
	return value
}
func attachDeletedDescendantUsage(raw json.RawMessage, usage SessionUsageSummary) json.RawMessage {
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil || object == nil {
		return raw
	}
	previous := object["deletedDescendantUsage"]
	if usage == (SessionUsageSummary{}) {
		if previous == nil {
			return raw
		}
		delete(object, "deletedDescendantUsage")
	} else {
		encoded, err := json.Marshal(usage)
		if err != nil {
			return raw
		}
		if string(previous) == string(encoded) {
			return raw
		}
		object["deletedDescendantUsage"] = encoded
	}
	next, err := json.Marshal(object)
	if err != nil {
		return raw
	}
	return next
}
func cloneRosterEntry(entry *types.AgentRosterEntry) types.AgentRosterEntry {
	copy := *entry
	copy.Summary = append(json.RawMessage(nil), entry.Summary...)
	if entry.QueuedChild != nil {
		v := *entry.QueuedChild
		copy.QueuedChild = &v
	}
	if entry.SeededCwd != nil {
		v := *entry.SeededCwd
		copy.SeededCwd = &v
	}
	if entry.StatusLabel != nil {
		v := *entry.StatusLabel
		copy.StatusLabel = &v
	}
	if entry.LastHeardFromAt != nil {
		v := *entry.LastHeardFromAt
		copy.LastHeardFromAt = &v
	}
	if entry.WorkerID != nil {
		v := *entry.WorkerID
		copy.WorkerID = &v
	}
	return copy
}
