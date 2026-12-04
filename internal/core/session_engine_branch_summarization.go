package core

import (
	"encoding/json"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

type BranchSummaryDetails struct {
	ReadFiles     []string `json:"readFiles"`
	ModifiedFiles []string `json:"modifiedFiles"`
}
type BranchSummaryResult struct {
	Summary                  *string
	ReadFiles, ModifiedFiles []string
	Aborted                  bool
	Error                    *string
	Usage                    *types.Usage
	Model                    *[2]string
}
type BranchPreparation struct {
	Messages    []types.AgentMessage
	FileOps     FileOperations
	TotalTokens uint64
}
type CollectEntriesResult struct {
	Entries          []types.FileEntry
	CommonAncestorID *string
}
type branchEntryIdentity struct {
	ID       string  `json:"id"`
	ParentID *string `json:"parentId"`
	Type     string  `json:"type"`
}

func branchEntryMeta(entry types.FileEntry) (branchEntryIdentity, bool) {
	raw := entry.Data
	if len(raw) == 0 {
		raw = entry.Raw
	}
	var meta branchEntryIdentity
	if len(raw) > 0 && json.Unmarshal(raw, &meta) == nil && meta.ID != "" {
		return meta, true
	}
	if entry.ID != "" {
		return branchEntryIdentity{ID: entry.ID, ParentID: entry.ParentID, Type: entry.Type}, true
	}
	return meta, false
}
func parentPath(entries []types.FileEntry, leafID string) []string {
	path := make([]string, 0)
	current := leafID
	for current != "" {
		var found *types.FileEntry
		for i := range entries {
			meta, ok := branchEntryMeta(entries[i])
			if ok && meta.ID == current {
				found = &entries[i]
				break
			}
		}
		if found == nil {
			break
		}
		meta, _ := branchEntryMeta(*found)
		path = append(path, current)
		if meta.ParentID == nil {
			break
		}
		current = *meta.ParentID
	}
	return path
}

// CollectEntriesForBranchSummary returns the old branch path after its nearest
// common ancestor with the destination, in transcript order.
func CollectEntriesForBranchSummary(entries []types.FileEntry, oldLeafID *string, targetID string) CollectEntriesResult {
	if oldLeafID == nil {
		return CollectEntriesResult{Entries: []types.FileEntry{}}
	}
	oldPath := parentPath(entries, *oldLeafID)
	oldSet := make(map[string]struct{}, len(oldPath))
	for _, id := range oldPath {
		oldSet[id] = struct{}{}
	}
	targetPath := parentPath(entries, targetID)
	var common *string
	for i := len(targetPath) - 1; i >= 0; i-- {
		if _, ok := oldSet[targetPath[i]]; ok {
			id := targetPath[i]
			common = &id
			break
		}
	}
	collected := make([]types.FileEntry, 0)
	current := *oldLeafID
	for current != "" {
		if common != nil && current == *common {
			break
		}
		var found *types.FileEntry
		for i := range entries {
			meta, ok := branchEntryMeta(entries[i])
			if ok && meta.ID == current {
				found = &entries[i]
				break
			}
		}
		if found == nil {
			break
		}
		collected = append(collected, *found)
		meta, _ := branchEntryMeta(*found)
		if meta.ParentID == nil {
			break
		}
		current = *meta.ParentID
	}
	for left, right := 0, len(collected)-1; left < right; left, right = left+1, right-1 {
		collected[left], collected[right] = collected[right], collected[left]
	}
	return CollectEntriesResult{Entries: collected, CommonAncestorID: common}
}
func branchSummaryMessage(entry types.FileEntry) (types.AgentMessage, bool) {
	raw := entry.Data
	if len(raw) == 0 {
		raw = entry.Raw
	}
	var envelope struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &envelope) != nil {
		return types.AgentMessage{}, false
	}
	// The payload decoder is deliberately selected by entry kind; metadata and
	// unknown fields remain in the source entry and are not rewritten.
	var msg types.AgentMessage
	switch strings.ToLower(envelope.Type) {
	case "message":
		if json.Unmarshal(envelope.Data, &msg) == nil {
			return msg, true
		}
	}
	return msg, false
}
