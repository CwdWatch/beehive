package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
)

type stopTreeMember struct{ sessionID, sessionFile string }

// stopSessionTree returns the root and ledger descendants whose transcripts still exist.
func stopSessionTree(ledger *RlmSpawnLedger, rootSessionFile string) []stopTreeMember {
	root := CanonicalSessionPath(rootSessionFile)
	info, ok := ReadSessionInfo(root)
	id := ""
	if ok {
		id = info.ID
	} else {
		id = strings.TrimSuffix(filepath.Base(root), filepath.Ext(root))
	}
	if id == "" {
		return nil
	}
	members := []stopTreeMember{{id, root}}
	edges, _, err := ledger.Read()
	if err != nil {
		return members
	}
	rootPath := CanonicalSessionPath(rootSessionFile)
	parents := map[string]struct{}{rootPath: {}}
	visited := map[string]struct{}{rootPath: {}}
	for len(parents) > 0 {
		next := make(map[string]struct{})
		for _, edge := range edges {
			if _, reached := parents[CanonicalSessionPath(edge.Parent)]; !reached {
				continue
			}
			child := edge.Child
			canonical := CanonicalSessionPath(child)
			if _, seen := visited[canonical]; seen {
				continue
			}
			visited[canonical] = struct{}{}
			info, ok := ReadSessionInfo(child)
			if ok {
				members = append(members, stopTreeMember{info.ID, child})
			}
			next[canonical] = struct{}{}
		}
		parents = next
	}
	return members
}

func stopTreeCovered(members []stopTreeMember, liveFiles map[string]struct{}) bool {
	for _, member := range members {
		if _, ok := liveFiles[CanonicalSessionPath(member.sessionFile)]; ok {
			return true
		}
	}
	return false
}

// EnsureArchivedState persists the archive state left pending by a worker killed mid-close.
func EnsureArchivedState(rootSessionFile string) error {
	path := CanonicalSessionPath(rootSessionFile)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	if info, ok := ReadSessionInfo(path); ok && info.State != nil && *info.State == "archived" {
		return nil
	}
	session, err := OpenSessionFile(path)
	if err != nil {
		return err
	}
	state := []byte(`{"status":"archived"}`)
	// Session state rows are persisted in the transcript's normal ordered entry format.
	session.AppendEntry("session_state", map[string]json.RawMessage{"state": state}, NowISO())
	return session.Rewrite()
}

// finalizeArchivedStop cancels schedules and archives the root unless a live worker covers the tree.
func finalizeArchivedStop(ledger *RlmSpawnLedger, rootSessionFile string, liveFiles map[string]struct{}) (int, error) {
	members := stopSessionTree(ledger, rootSessionFile)
	if stopTreeCovered(members, liveFiles) {
		return 0, nil
	}
	cancelled, cancelErr := cancelScheduledJobsForMembers(members, liveFiles)
	archiveErr := EnsureArchivedState(rootSessionFile)
	if cancelErr != nil {
		return 0, cancelErr
	}
	return cancelled, archiveErr
}

// FinalizeArchivedStop applies schedule cancellation and transcript archival unless a live worker covers the tree.
func FinalizeArchivedStop(ledger *RlmSpawnLedger, rootSessionFile string, liveFiles map[string]struct{}) error {
	_, err := finalizeArchivedStop(ledger, rootSessionFile, liveFiles)
	return err
}

// appendDeletedChildUsageAmendments snapshots the deleted transcript's own spend onto
// every matching tombstoned edge. It returns nil when the path is not a deleted child.
func appendDeletedChildUsageAmendments(ledger *RlmSpawnLedger, sessionFile, childID string) *int {
	path := CanonicalSessionPath(sessionFile)
	edges, _, err := ledger.Read()
	if err != nil {
		return nil
	}
	var tombstoned []ReplayLedgerEdge
	for _, edge := range edges {
		if edge.Deleted && CanonicalSessionPath(edge.Child) == path && (childID == "" || edge.ChildID == childID) {
			tombstoned = append(tombstoned, edge)
		}
	}
	if len(tombstoned) == 0 {
		return nil
	}
	totals := readSessionUsage(path)
	if totals == nil {
		n := 0
		return &n
	}
	summary := SessionUsageSummaryFrom(totals.Own)
	captured := 0
	if summary == nil {
		return &captured
	}
	for _, edge := range tombstoned {
		if err := ledger.AppendDeleteWithUsage(edge.ChildID, edge.Child, RlmLedgerDeleteReason(edge.DeleteReason), summary, nil); err == nil {
			captured++
		}
	}
	return &captured
}

// StopCleanupCallbacks bind cleanup decisions to a supervisor without making this file
// depend on the supervisor's registry, descriptor persistence, or logging implementation.
// Callers provide these operations at the lifecycle boundary, not dummy implementations.
type StopCleanupCallbacks struct {
	LiveSessionFiles       func() map[string]struct{}
	ResolveLedger          func() (*RlmSpawnLedger, error)
	PersistDescriptor      func(*StopCleanupDescriptor) error
	TransitionStop         func()
	CaptureUsage           func(ledger *RlmSpawnLedger, sessionFile, childID string) *int
	NoteUsageCaptured      func(source string, count int)
	RemoveSessionArtifacts func(sessionFile string)
	Log                    func(message string)
}

// StopCleanupDescriptor is the subset of the worker descriptor governing stop adoption.
type StopCleanupDescriptor struct {
	SessionFile     string
	StopRequestedAt *string
	ArchiveOnStop   *bool
}

// LiveSessionFiles canonicalizes the registry snapshot used to protect live owners.
func LiveSessionFiles(sessionFiles []string) map[string]struct{} {
	live := make(map[string]struct{}, len(sessionFiles))
	for _, file := range sessionFiles {
		if file != "" {
			live[CanonicalSessionPath(file)] = struct{}{}
		}
	}
	return live
}

// TombstonedChildAt identifies the deleted-child edge needed to resume an interrupted sweep.
func TombstonedChildAt(ledger *RlmSpawnLedger, sessionFile string) (string, bool) {
	edges, _, err := ledger.Read()
	if err != nil {
		return "", false
	}
	canonical := CanonicalSessionPath(sessionFile)
	for _, edge := range edges {
		if edge.Deleted && CanonicalSessionPath(edge.Child) == canonical {
			return edge.ChildID, true
		}
	}
	return "", false
}

// CaptureDeletedChildUsage resolves the ledger and asks the caller's blocking-work adapter to
// snapshot the frozen transcript. Capture is best effort; failures leave the lazy ledger fallback.
func CaptureDeletedChildUsage(callbacks StopCleanupCallbacks, sessionFile, childID, source string) {
	ledger, err := callbacks.ResolveLedger()
	if err != nil {
		callbacks.Log("deleted-child capture: could not resolve the spawn ledger")
		return
	}
	captured := callbacks.CaptureUsage(ledger, sessionFile, childID)
	count := 0
	if captured != nil {
		count = *captured
	}
	callbacks.NoteUsageCaptured(source, count)
}

func (s *Supervisor) captureDeletedChildUsage(ctx context.Context, sessionFile, childID, source string) {
	if ctx.Err() != nil {
		return
	}
	callbacks := StopCleanupCallbacks{
		ResolveLedger:     func() (*RlmSpawnLedger, error) { return s.rlmSpawnLedgerFor(nil) },
		CaptureUsage:      appendDeletedChildUsageAmendments,
		NoteUsageCaptured: s.noteDeletedChildUsageCaptured,
		Log:               s.logLine,
	}
	CaptureDeletedChildUsage(callbacks, sessionFile, childID, source)
}

// PersistRootStopIntent durably records archive intent before the worker receives stop.
func PersistRootStopIntent(descriptor *StopCleanupDescriptor, now string, persist func(*StopCleanupDescriptor) error, transition func()) error {
	if descriptor.StopRequestedAt == nil {
		descriptor.StopRequestedAt = &now
	}
	archive := true
	descriptor.ArchiveOnStop = &archive
	if err := persist(descriptor); err != nil {
		return err
	}
	transition()
	return nil
}

// PersistSessionStopIntent leaves the session resumable. A failed rewrite is tolerated only
// when a prior stop timestamp already proves that durable intent was previously recorded.
func PersistSessionStopIntent(descriptor *StopCleanupDescriptor, now string, persist func(*StopCleanupDescriptor) error, transition func()) error {
	oldAt, oldArchive := descriptor.StopRequestedAt, descriptor.ArchiveOnStop
	if descriptor.StopRequestedAt == nil {
		descriptor.StopRequestedAt = &now
	}
	if descriptor.ArchiveOnStop == nil {
		archive := false
		descriptor.ArchiveOnStop = &archive
	}
	if err := persist(descriptor); err != nil && oldAt == nil {
		descriptor.StopRequestedAt, descriptor.ArchiveOnStop = oldAt, oldArchive
		return err
	}
	transition()
	return nil
}

// FinalizeWorkerStop applies the post-stop archive/cancel, deleted-child capture, and sweep
// in order. Capture precedes artifact removal; adoption recovers the child id from a tombstone.
func FinalizeWorkerStop(callbacks StopCleanupCallbacks, sessionFile string, deletedChild *deletedChild) bool {
	if sessionFile == "" {
		return true
	}
	ledger, err := callbacks.ResolveLedger()
	if err != nil {
		callbacks.Log(fmt.Sprintf("stop finalize: could not resolve the spawn ledger: %v", err))
		return false
	}
	live := callbacks.LiveSessionFiles()
	cancelled, archiveErr := finalizeArchivedStop(ledger, sessionFile, live)
	if cancelled > 0 {
		callbacks.Log(fmt.Sprintf("stop finalize: cancelled %d scheduled job(s) of %s", cancelled, sessionFile))
	}
	settled := archiveErr == nil
	if archiveErr != nil {
		callbacks.Log(fmt.Sprintf("stop finalize: could not archive %s: %v", sessionFile, archiveErr))
	}
	childID, source := "", ""
	if deletedChild != nil {
		childID, source = string(deletedChild.rlmChildID), "rlm_delete"
	} else if tombstonedID, ok := TombstonedChildAt(ledger, sessionFile); ok {
		childID, source = tombstonedID, "adoption"
	}
	if source != "" {
		CaptureDeletedChildUsage(callbacks, sessionFile, childID, source)
		callbacks.RemoveSessionArtifacts(sessionFile)
	}
	return settled
}

// FinalizeOwnedStop cancels a client-owned worker's schedules while preserving stores
// belonging to any other live worker in its descendant tree.
func FinalizeOwnedStop(callbacks StopCleanupCallbacks, sessionFile string) {
	if sessionFile == "" {
		return
	}
	ledger, err := callbacks.ResolveLedger()
	if err != nil {
		return
	}
	live := callbacks.LiveSessionFiles()
	delete(live, CanonicalSessionPath(sessionFile))
	cancelled, err := cancelScheduledJobsForMembers(stopSessionTree(ledger, sessionFile), live)
	if err != nil {
		callbacks.Log(fmt.Sprintf("owned stop: cron cancel failed: %v", err))
		return
	}
	if cancelled > 0 {
		callbacks.Log(fmt.Sprintf("owned stop: cancelled %d scheduled job(s) of %s", cancelled, sessionFile))
	}
}

func cancelScheduledJobsForMembers(members []stopTreeMember, liveFiles map[string]struct{}) (int, error) {
	if stopTreeCovered(members, liveFiles) {
		return 0, nil
	}
	store := core.NewSessionArtifactCronJobStore()
	registered := false
	for _, member := range members {
		dir, ok := SessionArtifactDir(member.sessionFile, member.sessionID)
		if !ok {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, core.SessionScheduledJobsFilename)); err != nil {
			continue
		}
		store.RegisterSessionArtifact(member.sessionID, dir)
		registered = true
	}
	if !registered {
		return 0, nil
	}
	total := 0
	for _, member := range members {
		rows, err := store.CancelJobsForSession(core.CancelJobsFilter{SessionFile: &member.sessionFile}, NowMillis())
		if err != nil {
			return 0, fmt.Errorf("cancel scheduled jobs: %w", err)
		}
		total += len(rows)
	}
	return total, nil
}
