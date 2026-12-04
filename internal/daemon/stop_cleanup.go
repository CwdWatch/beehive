package daemon

import (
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
	family, err := ledger.FamilyEdges([]string{rootSessionFile})
	if err != nil {
		return members
	}
	for _, edge := range family {
		child := edge.Child
		info, ok := ReadSessionInfo(child)
		if ok {
			members = append(members, stopTreeMember{info.ID, child})
		}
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
	session.AppendEntry("session_state", map[string]json.RawMessage{"state": state}, nowISO())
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
	totals, err := ReadSessionUsage(path)
	if err != nil {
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

func cancelScheduledJobsForMembers(members []stopTreeMember, liveFiles map[string]struct{}) (int, error) {
	if stopTreeCovered(members, liveFiles) {
		return 0, nil
	}
	store := core.NewAgentCronJobStoreForSessionArtifacts()
	registered := false
	for _, member := range members {
		dir, ok := SessionArtifactDir(member.sessionFile, member.sessionID)
		if !ok {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, SessionScheduledJobsFilename)); err != nil {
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
		rows, err := store.CancelJobsForSession(CancelJobsFilter{SessionFile: &member.sessionFile}, NowMillis())
		if err != nil {
			return 0, fmt.Errorf("cancel scheduled jobs: %w", err)
		}
		total += len(rows)
	}
	return total, nil
}
