package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/ai"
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
	meta := branchEntryIdentity{ID: entry.ID, ParentID: entry.ParentID, Type: entry.Type}
	if raw, ok := entry.Fields.Values["id"]; ok {
		_ = json.Unmarshal(raw, &meta.ID)
	}
	if raw, ok := entry.Fields.Values["parentId"]; ok && string(raw) != "null" {
		var parent string
		if json.Unmarshal(raw, &parent) == nil {
			meta.ParentID = &parent
		}
	}
	if raw, ok := entry.Fields.Values["type"]; ok {
		_ = json.Unmarshal(raw, &meta.Type)
	}
	return meta, meta.ID != ""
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
	fields := entry.Fields.Values
	timestamp := TimestampToMillis(entry.Timestamp)
	switch entry.Type {
	case "message":
		var message types.AgentMessage
		if json.Unmarshal(fields["message"], &message) != nil || message.Role == "" {
			return types.AgentMessage{}, false
		}
		return message, true
	case "custom_message":
		kind := rawString(fields, "customType")
		if kind == "harness_digest" || kind == IPYTHON_STATE_CUSTOM_TYPE {
			return types.AgentMessage{}, false
		}
		return customMessageAgentMessage(entry), true
	case "branch_summary":
		summary := rawString(fields, "summary")
		if summary == "" {
			return types.AgentMessage{}, false
		}
		return makeAgentMessage("branchSummary", map[string]any{"summary": summary, "fromId": rawString(fields, "fromId"), "timestamp": timestamp}), true
	case "compaction":
		summary := rawString(fields, "summary")
		var tokens uint64
		_ = json.Unmarshal(fields["tokensBefore"], &tokens)
		payload := map[string]any{"summary": summary, "tokensBefore": tokens, "timestamp": timestamp}
		for _, key := range []string{"customInstructions", "harnessDigest", "harnessStateFingerprint", "remote"} {
			if raw := fields[key]; len(raw) > 0 && string(raw) != "null" {
				payload[key] = json.RawMessage(raw)
			}
		}
		return makeAgentMessage("compactionSummary", payload), true
	default:
		return types.AgentMessage{}, false
	}
}

const branchSummaryPreamble = "The user explored a different conversation branch before returning here.\nSummary of that exploration:\n\n"
const branchSummaryPrompt = "Create a structured summary of this conversation branch for context when returning later.\n\nUse this EXACT format:\n\n## Goal\n[What was the user trying to accomplish in this branch?]\n\n## Constraints & Preferences\n- [Any constraints, preferences, or requirements mentioned]\n- [Or \"(none)\" if none were mentioned]\n\n## Progress\n### Done\n- [x] [Completed tasks/changes]\n\n### In Progress\n- [ ] [Work that was started but not finished]\n\n### Blocked\n- [Issues preventing progress, if any]\n\n## Outstanding Work\n- [Running subagents: name / task / status (recovery pointer: rlm.list_subagents())]\n- [Background bash handles: command / status (recovery: the [bash-done] notification; a lost handle cannot be re-awaited)]\n- [Active heartbeats and the goal: schedule / objective (recovery pointers: rlm_heartbeat.list() and goal.get())]\n- [Or \"(none)\" if nothing is in flight]\n\n## Key Decisions\n- **[Decision]**: [Brief rationale]\n\n## Next Steps\n1. [What should happen next to continue this work]\n\nKeep each section concise. Preserve exact file paths, function names, and error messages."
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
		meta, ok := branchEntryMeta(entry)
		if !ok || meta.Type != "branch_summary" {
			continue
		}
		fields := entry.Fields.Values
		var payload struct {
			FromHook *bool           `json:"fromHook"`
			Details  json.RawMessage `json:"details"`
		}
		_ = json.Unmarshal(fields["fromHook"], &payload.FromHook)
		payload.Details = fields["details"]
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
	liveRows := make([]agent.AgentMessage, len(entries))
	for i, entry := range entries {
		if entry.Type == "message" {
			_ = json.Unmarshal(entry.Fields.Values["message"], &liveRows[i])
		}
	}
	releaseMask := LoopReleaseMask(liveRows)
	total := uint64(0)
	for i := len(entries) - 1; i >= 0; i-- {
		message, ok := branchSummaryMessage(entries[i])
		if !ok {
			continue
		}
		var live agent.AgentMessage
		if json.Unmarshal(message.Raw, &live) != nil {
			continue
		}
		effect := releaseEffect(releaseMask, i)
		if effect == ReleaseEffectOmit {
			continue
		}
		if effect == ReleaseEffectBody && live.ToolResult != nil {
			projected := cloneWithReleasedBody(*live.ToolResult)
			live.ToolResult = &projected
		}
		if !enabled {
			filtered := WithoutRefinements([]agent.AgentMessage{live})
			if len(filtered) == 0 {
				continue
			}
			live = filtered[0]
		}
		message.Raw, _ = json.Marshal(live)
		ExtractFileOpsFromMessage(message, &prep.FileOps)
		size := estimateProjectedTokens(live)
		if budget > 0 && total+size > budget {
			meta, _ := branchEntryMeta(entries[i])
			if (meta.Type == "compaction" || meta.Type == "branch_summary") && total < budget*9/10 {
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
	messages := make([]AgentMessage, 0, len(prep.Messages))
	for _, message := range prep.Messages {
		var row AgentMessage
		if json.Unmarshal(message.Raw, &row) == nil {
			switch row.RoleName() {
			case "branchSummary", "compactionSummary", "bashExecution":
				row.Content = message.Raw
			}
			messages = append(messages, row)
		}
	}
	conversation := SerializeSummaryConversation(ConvertToLLM(messages))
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
	var promptChars uint64
	for _, message := range request {
		if message.Role != "user" {
			continue
		}
		var user types.UserMessage
		if json.Unmarshal(message.Raw, &user) != nil {
			continue
		}
		content, err := json.Marshal(user.Content)
		if err == nil {
			promptChars += estimateUserContentChars(content)
		}
	}
	tokens := (promptChars + 3) / 4
	system := (uint64(len([]rune(SummarizationSystemPrompt))) + 3) / 4
	estimate := saturatingAdd(saturatingAdd(system, tokens), branchSummaryMaxTokens)
	return max(estimate, saturatingAdd(reserve, tokens))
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
	enabled := true
	if options.Auxiliary != nil {
		settings := NewSettingsManager(NewFileSettingsStorage(options.Auxiliary.Cwd, options.Auxiliary.AgentDir))
		enabled = settings.GetHarnessRefinements()
	}
	request, prep := BuildBranchSummaryRequestWithRefinements(entries, budget, options.CustomInstructions, options.ReplaceInstructions, enabled)
	if len(request) == 0 {
		read, modified := ComputeFileLists(prep.FileOps)
		return BranchSummaryResult{Summary: stringPtr("No content to summarize"), ReadFiles: read, ModifiedFiles: modified}
	}
	response := completeBranchSummary(ctx, entries, options, reserve, enabled)
	if response.Error != nil {
		return BranchSummaryResult{Error: response.Error}
	}
	if response.Aborted {
		return BranchSummaryResult{Aborted: true}
	}
	if response.NoContent {
		read, modified := ComputeFileLists(response.Preparation.FileOps)
		return BranchSummaryResult{Summary: stringPtr("No content to summarize"), ReadFiles: read, ModifiedFiles: modified}
	}
	result := FinalizeBranchSummary(response.Text, response.Preparation)
	result.Usage, result.Model = response.Usage, response.Model
	return result
}

type branchSummaryCompletion struct {
	Text               string
	Aborted, NoContent bool
	Error              *string
	Model              *[2]string
	Usage              *types.Usage
	Preparation        BranchPreparation
}

func completeBranchSummary(ctx context.Context, entries []types.FileEntry, options GenerateBranchSummaryOptions, reserve uint64, enabled bool) branchSummaryCompletion {
	if options.Model == nil {
		return branchSummaryCompletion{Error: stringPtr("branch summary requires a model")}
	}
	model := *options.Model
	apiKey := options.APIKey
	var headers map[string]string
	if options.Auxiliary != nil {
		required := EstimateBranchSummaryRequestTokens(entries, model.ContextWindow, reserve, options.CustomInstructions, options.ReplaceInstructions)
		routed := ResolveAuxiliaryModel(*options.Auxiliary, "branch summary", model, apiKey, &required)
		model, apiKey, headers = routed.Model, routed.APIKey, routed.Headers
	}
	window := model.ContextWindow
	if window == 0 {
		window = 128000
	}
	tokenBudget := uint64(0)
	if reserve < window {
		tokenBudget = window - reserve
	}
	request, preparation := BuildBranchSummaryRequestWithRefinements(entries, tokenBudget, options.CustomInstructions, options.ReplaceInstructions, enabled)
	if len(request) == 0 {
		return branchSummaryCompletion{NoContent: true, Preparation: preparation}
	}
	messages := make([]types.Message, 0, len(request))
	for _, row := range request {
		if row.Role != "user" {
			continue
		}
		var user types.UserMessage
		if json.Unmarshal(row.Raw, &user) == nil {
			messages = append(messages, types.Message{Role: "user", User: &user})
		}
	}
	if len(messages) == 0 {
		return branchSummaryCompletion{Error: stringPtr("branch summary request has no provider messages")}
	}
	systemPrompt := SummarizationSystemPrompt
	context := types.Context{SystemPrompt: &systemPrompt, Messages: messages}
	maxTokens := branchSummaryMaxTokens
	transport := types.TransportSse
	streamOptions := ai.SimpleStreamOptionsFromBase(ai.StreamOptions{Signal: ctx, MaxTokens: &maxTokens, APIKey: apiKey, SessionID: options.SessionID, Transport: &transport, Headers: headers})
	streamOptions.Reasoning = types.MinimumReasoning(&model)
	response, err := ai.CompleteSimple(&model, &context, &streamOptions)
	if err != nil {
		return branchSummaryCompletion{Error: stringPtr(fmt.Sprintf("%+v", err))}
	}
	if response.StopReason == types.StopReasonAborted {
		return branchSummaryCompletion{Aborted: true}
	}
	if response.StopReason == types.StopReasonError {
		message := "Summarization failed"
		if response.ErrorMessage != nil {
			message = *response.ErrorMessage
		}
		return branchSummaryCompletion{Error: &message}
	}
	text := make([]string, 0, len(response.Content))
	for _, block := range response.Content {
		if block.Type == "text" && block.Text != nil {
			text = append(text, block.Text.Text)
		}
	}
	completion := branchSummaryCompletion{Text: strings.Join(text, "\n"), Preparation: preparation}
	if response.Usage.TotalTokens > 0 {
		usage := response.Usage
		completion.Usage = &usage
	}
	modelRef := [2]string{model.Provider, model.ID}
	completion.Model = &modelRef
	return completion
}

func stringPtr(value string) *string { return &value }
