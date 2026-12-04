package core

import (
	"context"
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
		var content map[string]json.RawMessage
		if json.Unmarshal(envelope.Data, &content) != nil {
			return msg, false
		}
		var role string
		_ = json.Unmarshal(content["role"], &role)
		msg.Role = role
		msg.Raw = append(json.RawMessage(nil), envelope.Data...)
		return msg, role != ""
	case "custommessage", "custom_message":
		var payload struct {
			CustomType string          `json:"customType"`
			Content    json.RawMessage `json:"content"`
			Display    bool            `json:"display"`
			Timestamp  uint64          `json:"timestamp"`
		}
		if json.Unmarshal(envelope.Data, &payload) != nil || payload.CustomType == "harness_digest" || payload.CustomType == IPYTHON_STATE_CUSTOM_TYPE {
			return msg, false
		}
		msg.Role = "custom"
		msg.Raw, _ = json.Marshal(map[string]any{"role": "custom", "customType": payload.CustomType, "content": payload.Content, "timestamp": payload.Timestamp})
		return msg, true
	case "branchsummary", "branch_summary":
		var payload struct {
			Summary   string `json:"summary"`
			Timestamp uint64 `json:"timestamp"`
		}
		if json.Unmarshal(envelope.Data, &payload) != nil {
			return msg, false
		}
		msg.Role = "branchSummary"
		msg.Raw, _ = json.Marshal(map[string]any{"role": "branchSummary", "summary": payload.Summary, "timestamp": payload.Timestamp})
		return msg, true
	case "compaction", "compactionSummary", "compaction_summary":
		var payload struct {
			Summary   string `json:"summary"`
			Timestamp uint64 `json:"timestamp"`
		}
		if json.Unmarshal(envelope.Data, &payload) != nil {
			return msg, false
		}
		msg.Role = "compactionSummary"
		msg.Raw, _ = json.Marshal(map[string]any{"role": "compactionSummary", "summary": payload.Summary, "timestamp": payload.Timestamp})
		return msg, true
	}
	return msg, false
}

const branchSummaryPreamble = "The user explored a different conversation branch before returning here.\nSummary of that exploration:\n\n"
const branchSummaryPrompt = "Create a structured summary of this conversation branch for context when returning later.\n\nUse this EXACT format:\n\n## Goal\n[What was the user trying to accomplish in this branch?]\n\n## Constraints & Preferences\n- [Any constraints, preferences, or requirements mentioned]\n- [Or \"(none)\" if none were mentioned]\n\n## Progress\n### Done\n- [x] [Completed tasks/changes]\n\n### In Progress\n- [ ] [Work that was started but not finished]\n\n### Blocked\n- [Issues preventing progress, if any]\n\n## Outstanding Work\n- [Running subagents: name / task / status (recovery pointer: rlm.list_subagents())]\n- [Background bash handles: command / status (recovery: the [bash-done] notification; a lost handle cannot be re-awaited)]\n- [Active heartbeats and the goal: schedule / objective (recovery pointers: rlm_heartbeat.list() and goal.get())]\n- [Or \"(none)\" if nothing is in flight]\n\n## Key Decisions\n- **[Decision]**: [Brief rationale]\n\n## Important Context\n- [Critical information needed when returning to this branch]"
const DefaultBranchReserveTokens uint64 = 16384
const branchSummaryMaxTokens uint64 = 2048

type GenerateBranchSummaryOptions struct {
	Model               *types.Model
	APIKey              *string
	CustomInstructions  *string
	ReplaceInstructions bool
	ReserveTokens       uint64
	Auxiliary           *AuxiliaryModelContext
	SessionID           *string
}

func prepareBranchEntries(entries []types.FileEntry, budget uint64, enabled bool) BranchPreparation {
	prep := BranchPreparation{FileOps: FileOperations{Read: map[string]struct{}{}, Written: map[string]struct{}{}, Edited: map[string]struct{}{}}}
	// Preserve cumulative path facts from prior non-hook summaries.
	for _, entry := range entries {
		raw := entry.Data
		if len(raw) == 0 {
			raw = entry.Raw
		}
		meta := branchEntryMeta(entry)
		if meta.Type != "branchSummary" {
			continue
		}
		var payload struct {
			FromHook *bool           `json:"fromHook"`
			Details  json.RawMessage `json:"details"`
		}
		_ = json.Unmarshal(raw, &payload)
		if payload.FromHook != nil && *payload.FromHook {
			continue
		}
		var details BranchSummaryDetails
		if json.Unmarshal(payload.Details, &details) == nil {
			for _, path := range details.ReadFiles {
				prep.FileOps.Read[path] = struct{}{}
			}
			for _, path := range details.ModifiedFiles {
				prep.FileOps.Edited[path] = struct{}{}
			}
		}
	}
	total := uint64(0)
	for i := len(entries) - 1; i >= 0; i-- {
		message, ok := branchSummaryMessage(entries[i])
		if !ok {
			continue
		}
		ExtractFileOpsFromMessage(message, &prep.FileOps)
		size := uint64(len(message.Raw)+3) / 4
		if budget > 0 && total+size > budget {
			meta := branchEntryMeta(entries[i])
			if (meta.Type == "compactionSummary" || meta.Type == "branchSummary") && total < budget*9/10 {
				prep.Messages = append([]types.AgentMessage{message}, prep.Messages...)
				total += size
			}
			break
		}
		prep.Messages = append([]types.AgentMessage{message}, prep.Messages...)
		total += size
	}
	prep.TotalTokens = total
	return prep
}
func userAgentMessage(text string) types.AgentMessage {
	raw, _ := json.Marshal(map[string]any{"role": "user", "content": text, "timestamp": uint64(0)})
	return types.AgentMessage{Role: "user", Raw: raw}
}
func BuildBranchSummaryRequest(entries []types.FileEntry, budget uint64, custom *string, replace bool) ([]types.AgentMessage, BranchPreparation) {
	return BuildBranchSummaryRequestWithRefinements(entries, budget, custom, replace, true)
}
func BuildBranchSummaryRequestWithRefinements(entries []types.FileEntry, budget uint64, custom *string, replace, enabled bool) ([]types.AgentMessage, BranchPreparation) {
	prep := prepareBranchEntries(entries, budget, enabled)
	if len(prep.Messages) == 0 {
		return []types.AgentMessage{}, prep
	}
	conversation := SerializeConversation(prep.Messages)
	instructions := branchSummaryPrompt
	if custom != nil {
		if replace {
			instructions = *custom
		} else {
			instructions += "\n\nAdditional focus: " + *custom
		}
	}
	prompt := "<conversation>\n" + conversation + "\n</conversation>\n\n" + instructions
	return []types.AgentMessage{userAgentMessage(prompt)}, prep
}
func FinalizeBranchSummary(response string, prep BranchPreparation) BranchSummaryResult {
	read, modified := ComputeFileLists(prep.FileOps)
	summary := branchSummaryPreamble + response
	summary += FormatFileOperations(read, modified)
	if summary == "" {
		summary = "No summary generated"
	}
	return BranchSummaryResult{Summary: &summary, ReadFiles: read, ModifiedFiles: modified}
}
func EstimateBranchSummaryRequestTokens(entries []types.FileEntry, contextWindow, reserve uint64, custom *string, replace bool) uint64 {
	window := contextWindow
	if window == 0 {
		window = 128000
	}
	budget := window
	if reserve >= budget {
		budget = 0
	} else {
		budget -= reserve
	}
	request, _ := BuildBranchSummaryRequest(entries, budget, custom, replace)
	if len(request) == 0 {
		return reserve + 1
	}
	tokens := uint64(0)
	for _, message := range request {
		tokens += (uint64(len(message.Raw)) + 3) / 4
	}
	system := (uint64(len([]rune(SummarizationSystemPrompt))) + 3) / 4
	estimate := system + tokens + branchSummaryMaxTokens
	if reserve+tokens > estimate {
		estimate = reserve + tokens
	}
	return estimate
}
func GenerateBranchSummary(ctx context.Context, entries []types.FileEntry, options GenerateBranchSummaryOptions) BranchSummaryResult {
	window := uint64(128000)
	if options.Model != nil && options.Model.ContextWindow > 0 {
		window = options.Model.ContextWindow
	}
	reserve := options.ReserveTokens
	if reserve == 0 {
		reserve = DefaultBranchReserveTokens
	}
	budget := window
	if reserve >= budget {
		budget = 0
	} else {
		budget -= reserve
	}
	request, prep := BuildBranchSummaryRequest(entries, budget, options.CustomInstructions, options.ReplaceInstructions)
	if len(request) == 0 {
		read, modified := ComputeFileLists(prep.FileOps)
		return BranchSummaryResult{Summary: stringPtr("No content to summarize"), ReadFiles: read, ModifiedFiles: modified}
	}
	// The provider adapter owns transport, auxiliary model routing, cancellation,
	// diagnostics and usage attribution. Keep this request on that seam.
	response, err := CompleteBranchSummary(ctx, request, options)
	if err != nil {
		return BranchSummaryResult{Error: stringPtr(err.Error())}
	}
	if response.Aborted {
		return BranchSummaryResult{Aborted: true}
	}
	if response.Error != nil {
		return BranchSummaryResult{Error: response.Error}
	}
	result := FinalizeBranchSummary(response.Text, prep)
	result.Usage = response.Usage
	result.Model = response.Model
	return result
}
func stringPtr(value string) *string { return &value }
