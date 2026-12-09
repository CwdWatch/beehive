package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

const (
	ReconciliationBackoff    = 250 * time.Millisecond
	ReconciliationBackoffMax = 5 * time.Second
)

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

// PendingIdentity contains the durable side-record payload used to repair a move.
type PendingIdentity struct{ SessionID, SessionFile, MovedAt string }

// RootIdentityState is the adapter contract for applying root identity follows.
// Implementations serialize descriptor access; SetRootIdentity must update the durable
// descriptor identity, session file and replay create-command path, and clear no-session
// replay mode. PersistRootIdentity writes the descriptor atomically; RecordIdentityBinding
// updates the active-session binding table. Side-record operations address the descriptor's
// sibling identity-pending file.
type RootIdentityState interface {
	IdentityDescriptor() (rootID, sessionFile, updatedAt string)
	SetRootIdentity(rootID, sessionFile string)
	PersistRootIdentity() error
	ReadIdentityPending() *PendingIdentity
	ClearIdentityPending() error
	WriteIdentityPending(sessionID, sessionFile, movedAt string) error
	MarkIdentityPersistPending(bool)
	RecordIdentityBinding(sessionID, sessionFile string)
	IdentityPersistPending() bool
	NoteIdentityPersistFailed()
	LogIdentity(string)
}

// ApplyIdentityPending applies a durable pending move before routing/relaunch.
// Strict timestamp ordering prevents an obsolete side record from rolling back a later move.
func ApplyIdentityPending(state RootIdentityState) {
	pending := state.ReadIdentityPending()
	if pending == nil {
		return
	}
	_, _, updated := state.IdentityDescriptor()
	if !IdentityPendingApplies(updated, pending.MovedAt) {
		if err := state.ClearIdentityPending(); err != nil {
			state.LogIdentity("obsolete identity-pending record did not clear: " + err.Error())
		}
		return
	}
	state.SetRootIdentity(pending.SessionID, pending.SessionFile)
	if err := state.PersistRootIdentity(); err != nil {
		state.MarkIdentityPersistPending(true)
		state.LogIdentity("boot applied pending identity but descriptor persist failed; repair on roster write: " + err.Error())
		return
	}
	state.MarkIdentityPersistPending(false)
	if err := state.ClearIdentityPending(); err != nil {
		state.LogIdentity("identity-pending record did not clear after boot repair: " + err.Error())
	}
}

// StartIdentityReconciliationRetry launches the bounded-cadence repair loop in background.
func StartIdentityReconciliationRetry(ctx context.Context, shuttingDown, quarantined func() bool, registered func() bool, pull func() bool) {
	go RetryIdentityReconciliationUntil(ctx, shuttingDown, quarantined, registered, pull)
}

// RetryIdentityReconciliation retries a quarantined resident with capped backoff.
// The pull callback returns true only when the accepted root roster row lands.
func RetryIdentityReconciliation(ctx context.Context, quarantined func() bool, registered func() bool, pull func() bool) {
	RetryIdentityReconciliationUntil(ctx, func() bool { return false }, quarantined, registered, pull)
}

// RetryIdentityReconciliationUntil additionally stops when supervisor shutdown begins.
func RetryIdentityReconciliationUntil(ctx context.Context, shuttingDown, quarantined func() bool, registered func() bool, pull func() bool) {
	delay := ReconciliationBackoff
	for {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if delay < ReconciliationBackoffMax {
			delay *= 2
			if delay > ReconciliationBackoffMax {
				delay = ReconciliationBackoffMax
			}
		}
		if shuttingDown() || !quarantined() || !registered() {
			return
		}
		if pull() {
			return
		}
	}
}

// FollowRootIdentity updates the durable identity, binding, and retry marker as one follow.
// The caller holds the descriptor lock while invoking this function.
// RootRosterLookup resolves the live root row by its active-session address.
type RootRosterLookup interface {
	RootRosterSummary(activeSessionID string) (map[string]any, bool)
}

var _ RootRosterLookup = (*Supervisor)(nil)

// SyncRootIdentityFromRoster follows the root row for a worker address. Missing rows
// keep quarantine active; a root row with no durable session identity is nevertheless live.
func SyncRootIdentityFromRoster(state RootIdentityState, roster RootRosterLookup, activeSessionID, movedAt string) bool {
	summary, found := roster.RootRosterSummary(activeSessionID)
	return FollowRootRosterSummary(state, found, summary, movedAt)
}

// FollowRootRosterSummary applies the roster's root row. Missing durable identity means
// the root row is valid but has no file to follow; a missing root row is not reconciled.
func FollowRootRosterSummary(state RootIdentityState, rootRow bool, summary map[string]any, movedAt string) bool {
	if !rootRow {
		return false
	}
	sessionID, idOK := summary["sessionId"].(string)
	sessionFile, fileOK := summary["sessionFile"].(string)
	if !idOK || !fileOK || sessionID == "" || sessionFile == "" {
		return true
	}
	return FollowRootIdentity(state, sessionID, sessionFile, movedAt)
}

func FollowRootIdentity(state RootIdentityState, sessionID, sessionFile, movedAt string) bool {
	if sessionID == "" || sessionFile == "" {
		return false
	}
	rootID, file, _ := state.IdentityDescriptor()
	if rootID == sessionID && file == sessionFile && !state.IdentityPersistPending() {
		state.RecordIdentityBinding(sessionID, sessionFile)
		return true
	}
	state.SetRootIdentity(sessionID, sessionFile)
	err := state.PersistRootIdentity()
	if err != nil {
		// Retry once before recording the durable side record.
		err = state.PersistRootIdentity()
	}
	if err == nil {
		state.MarkIdentityPersistPending(false)
		if clearErr := state.ClearIdentityPending(); clearErr != nil {
			state.LogIdentity("identity-pending record did not clear: " + clearErr.Error())
		}
	} else {
		state.MarkIdentityPersistPending(true)
		if pendingErr := state.WriteIdentityPending(sessionID, sessionFile, movedAt); pendingErr != nil {
			state.LogIdentity("identity move persisted neither descriptor nor pending record: " + pendingErr.Error())
		}
		state.LogIdentity("identity move persist failed; pending side record carries the move: " + err.Error())
		state.NoteIdentityPersistFailed()
	}
	state.RecordIdentityBinding(sessionID, sessionFile)
	state.LogIdentity("session identity moved: worker now serves its current session")
	return true
}

// supervisorResidentIdentityState applies identity changes to the resident's durable record.
// The caller owns resident.mu while this adapter is used.
type supervisorResidentIdentityState struct {
	supervisor             *Supervisor
	resident               *ResidentWorker
	sessionID, sessionFile string
}

func (state *supervisorResidentIdentityState) IdentityDescriptor() (string, string, string) {
	record, err := readOrderedDescriptor(state.resident.DescriptorPath)
	if err != nil {
		return "", state.resident.Descriptor.SessionFile, ""
	}
	return orderedString(record, "rootSessionId"), orderedString(record, "sessionFile"), orderedString(record, "updatedAt")
}
func (state *supervisorResidentIdentityState) SetRootIdentity(sessionID, sessionFile string) {
	state.sessionID, state.sessionFile = sessionID, sessionFile
	state.resident.Descriptor.RootSessionID = &sessionID
	state.resident.Descriptor.SessionFile = sessionFile
	state.resident.Descriptor.CreateCommand.SessionPath = &sessionFile
	state.resident.Descriptor.CreateCommand.NoSession = nil
}
func (state *supervisorResidentIdentityState) PersistRootIdentity() error {
	record, err := readOrderedDescriptor(state.resident.DescriptorPath)
	if err != nil {
		return err
	}
	record.Set("rootSessionId", rootIdentityJSONString(state.sessionID))
	record.Set("sessionFile", rootIdentityJSONString(state.sessionFile))
	record.Set("updatedAt", rootIdentityJSONString(NowISO()))
	command := types.NewOrderedObject()
	if raw := record.Values["createCommand"]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &command); err != nil {
			return fmt.Errorf("decode worker create command: %w", err)
		}
	}
	command.Set("sessionPath", rootIdentityJSONString(state.sessionFile))
	command.Set("noSession", json.RawMessage("null"))
	commandRaw, err := json.Marshal(command)
	if err != nil {
		return err
	}
	record.Set("createCommand", commandRaw)
	encoded, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err := writeDescriptorAtomic(state.resident.DescriptorPath, encoded); err != nil {
		return err
	}
	return nil
}
func (state *supervisorResidentIdentityState) ReadIdentityPending() *PendingIdentity {
	return readIdentityPendingFile(state.resident.DescriptorPath)
}
func (state *supervisorResidentIdentityState) ClearIdentityPending() error {
	return clearIdentityPendingFile(state.resident.DescriptorPath)
}
func (state *supervisorResidentIdentityState) WriteIdentityPending(id, file, movedAt string) error {
	return writeIdentityPendingFile(state.resident.DescriptorPath, id, file, movedAt)
}
func (state *supervisorResidentIdentityState) MarkIdentityPersistPending(value bool) {
	state.resident.identityPersistPending = value
}
func (state *supervisorResidentIdentityState) RecordIdentityBinding(id, file string) {
	active := state.resident.WorkerID
	if err := state.supervisor.RecordSessionBinding(active, &id, &file); err != nil {
		state.supervisor.logLine(err.Error())
	}
}
func (state *supervisorResidentIdentityState) IdentityPersistPending() bool {
	return state.resident.identityPersistPending
}
func (state *supervisorResidentIdentityState) NoteIdentityPersistFailed() {
	state.supervisor.noteDaemonEvent("root_identity_persist_failed", "")
}
func (state *supervisorResidentIdentityState) LogIdentity(message string) {
	state.supervisor.logLine(message)
}

func readOrderedDescriptor(path string) (types.OrderedObject, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return types.OrderedObject{}, fmt.Errorf("read worker descriptor: %w", err)
	}
	var record types.OrderedObject
	if err := json.Unmarshal(data, &record); err != nil {
		return types.OrderedObject{}, fmt.Errorf("decode worker descriptor: %w", err)
	}
	return record, nil
}
func orderedString(record types.OrderedObject, key string) string {
	var value string
	_ = json.Unmarshal(record.Values[key], &value)
	return value
}
func rootIdentityJSONString(value string) json.RawMessage {
	encoded, _ := json.Marshal(value)
	return encoded
}
func writeDescriptorAtomic(path string, data []byte) error {
	directory := filepath.Dir(path)
	file, err := os.CreateTemp(directory, ".worker-descriptor-*")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	if err = file.Chmod(0o600); err == nil {
		_, err = file.Write(data)
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(temp, path); err != nil {
		return err
	}
	dir, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
func identityPendingFile(path string) string {
	return strings.TrimSuffix(path, filepath.Ext(path)) + ".identity-pending"
}
func readIdentityPendingFile(path string) *PendingIdentity {
	data, err := os.ReadFile(identityPendingFile(path))
	if err != nil {
		return nil
	}
	var record struct {
		SessionID   string `json:"sessionId"`
		SessionFile string `json:"sessionFile"`
		MovedAt     string `json:"movedAt"`
	}
	if json.Unmarshal(data, &record) != nil {
		return nil
	}
	return &PendingIdentity{SessionID: record.SessionID, SessionFile: record.SessionFile, MovedAt: record.MovedAt}
}
func writeIdentityPendingFile(path, sessionID, sessionFile, movedAt string) error {
	if movedAt == "" {
		movedAt = NowISO()
	}
	data, err := json.Marshal(struct {
		SessionID   string `json:"sessionId"`
		SessionFile string `json:"sessionFile"`
		MovedAt     string `json:"movedAt"`
	}{sessionID, sessionFile, movedAt})
	if err != nil {
		return err
	}
	return writeDescriptorAtomic(identityPendingFile(path), data)
}
func clearIdentityPendingFile(path string) error {
	err := os.Remove(identityPendingFile(path))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("remove identity-pending record: %w", err)
	}
	return nil
}

// applyIdentityPending repairs the durable identity before adoption can route or relaunch.
func (s *Supervisor) applyIdentityPending(_ context.Context, resident *ResidentWorker) {
	resident.mu.Lock()
	defer resident.mu.Unlock()
	ApplyIdentityPending(&supervisorResidentIdentityState{supervisor: s, resident: resident})
}

// spawnIdentityReconciliationRetry keeps a quarantined resident fenced until its own live
// roster word arrives or the worker leaves the registry.
func (s *Supervisor) spawnIdentityReconciliationRetry(resident *ResidentWorker) {
	StartIdentityReconciliationRetry(context.Background(),
		func() bool { return s.shuttingDown.Load() }, resident.IsIdentityQuarantined,
		func() bool { return s.registry.Get(resident.WorkerID) != nil },
		func() bool { return s.RefreshRosterEntry(context.Background(), resident) },
	)
}

// RootRosterSummary resolves the roster row for an active session under rosterMu.
func (s *Supervisor) RootRosterSummary(activeSessionID string) (map[string]any, bool) {
	if s.roster == nil {
		s.logLine("root identity roster lookup is unavailable")
		return nil, false
	}
	s.rosterMu.Lock()
	entry := s.roster.ByActiveSessionID(activeSessionID)
	s.rosterMu.Unlock()
	if entry == nil {
		return nil, false
	}
	var summary map[string]any
	if err := json.Unmarshal(entry.Summary, &summary); err != nil || summary == nil {
		return nil, false
	}
	return summary, true
}

// syncRootIdentityFromRoster follows only this worker's root row; child rows and missing
// rows cannot lift its identity quarantine. Caller holds resident.mu.
func (s *Supervisor) syncRootIdentityFromRoster(resident *ResidentWorker) bool {
	summary, found := s.RootRosterSummary(resident.WorkerID)
	return FollowRootRosterSummary(&supervisorResidentIdentityState{supervisor: s, resident: resident}, found, summary, NowISO())
}
