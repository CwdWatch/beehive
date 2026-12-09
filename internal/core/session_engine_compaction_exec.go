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

const SummarizationPrompt = "The messages above are a conversation to summarize. Create a structured context checkpoint summary that another LLM will use to continue the work.\n\nUse this EXACT format:\n\n## Goal\n[What is the user trying to accomplish? Can be multiple items if the session covers different tasks.]\n\n## Constraints & Preferences\n- [Any constraints, preferences, or requirements mentioned by user]\n- [Or \"(none)\" if none were mentioned]\n\n## Progress\n### Done\n- [x] [Completed tasks/changes]\n\n### In Progress\n- [ ] [Current work]\n\n### Blocked\n- [Issues preventing progress, if any]\n\n## Outstanding Work\n- [Running subagents: name / task / status (recovery pointer: rlm.list_subagents())]\n- [Background bash handles: command / status (recovery: the [bash-done] notification; a lost handle cannot be re-awaited)]\n- [Active heartbeats and the goal: schedule / objective (recovery pointers: rlm_heartbeat.list() and goal.get())]\n- [Or \"(none)\" if nothing is in flight]\n\n## Key Decisions\n- **[Decision]**: [Brief rationale]\n\n## Next Steps\n1. [Ordered list of what should happen next]\n\n## Critical Context\n- [Any data, examples, or references needed to continue]\n- [Or \"(none)\" if not applicable]\n\nKeep each section concise. Preserve exact file paths, function names, and error messages."
const KernelPersistSummaryNote = "Note: the Python kernel keeps running after this summary \u2014 every Python variable, import, and helper you defined stays available. The cells that defined them won't appear above, so record in the summary any names worth remembering so you reuse them instead of redefining them."
const TurnPrefixSummarizationPrompt = "This is the PREFIX of a turn that was too large to keep. The SUFFIX (recent work) is retained.\n\nSummarize the prefix to provide context for the retained suffix:\n\n## Original Request\n[What did the user ask for in this turn?]\n\n## Early Progress\n- [Key decisions and work done in the prefix]\n\n## Outstanding Work\n- [Running subagents, background bash handles, active heartbeats/goal started in the prefix and still in flight; or \"(none)\"]\n\n## Context for Suffix\n- [Information needed to understand the retained recent work]\n\nBe concise. Focus on what's needed to understand the kept suffix."
const UpdateSummarizationPrompt = "The messages above are NEW conversation messages to incorporate into the existing summary provided in <previous-summary> tags.\n\nUpdate the existing structured summary with new information. RULES:\n- PRESERVE all existing information from the previous summary\n- ADD new progress, decisions, and context from the new messages\n- UPDATE the Progress section: move items from \"In Progress\" to \"Done\" when completed\n- UPDATE \"Next Steps\" based on what was accomplished\n- PRESERVE exact file paths, function names, and error messages\n- PRESERVE the Outstanding Work section: update in-flight subagents, background bash handles, heartbeats, and the goal from the new messages\n- If something is no longer relevant, you may remove it\n\nUse this EXACT format:\n\n## Goal\n[Preserve existing goals, add new ones if the task expanded]\n\n## Constraints & Preferences\n- [Preserve existing, add new ones discovered]\n\n## Progress\n### Done\n- [x] [Include previously done items AND newly completed items]\n\n### In Progress\n- [ ] [Current work - update based on progress]\n\n### Blocked\n- [Current blockers - remove if resolved]\n\n## Outstanding Work\n- [Preserve in-flight subagents, background bash handles, heartbeats, and the goal; update statuses from the new messages]\n\n## Key Decisions\n- **[Decision]**: [Brief rationale] (preserve all previous, add new)\n\n## Next Steps\n1. [Update based on current state]\n\n## Critical Context\n- [Preserve important context, add new if needed]\n\nKeep each section concise. Preserve exact file paths, function names, and error messages."

const (
	NoPriorHistory = "No prior history."
)

type CompactionDetails struct {
	ReadFiles     []string `json:"readFiles"`
	ModifiedFiles []string `json:"modifiedFiles"`
}
type CompactionResult struct {
	Summary          string
	FirstKeptEntryID string
	TokensBefore     uint64
	Usage            *types.Usage
}
type SummarySlice struct {
	Summary   string
	Usage     *types.Usage
	Truncated bool
}
type SummaryDeltaSink func(string)

type summaryRefusalError struct{ message string }

func (e *summaryRefusalError) Error() string { return e.message }

func BuildSummarizationPrompt(customInstructions, previousSummary *string) string {
	base := SummarizationPrompt
	if previousSummary != nil {
		base = UpdateSummarizationPrompt
	}
	if customInstructions != nil {
		base += "\n\n<user-instructions>\nThe user provided these instructions for this summary. Follow them with high priority while keeping the section format above: emphasize what they ask to focus on, and preserve verbatim anything they ask to remember.\n" + *customInstructions + "\n</user-instructions>"
	}
	return base + "\n\n" + KernelPersistSummaryNote
}

func conversationBlock(messages []AgentMessage) string {
	return "<conversation>\n" + SerializeSummaryConversation(messages) + "\n</conversation>\n\n"
}
func summaryUserRequest(text string) []AgentMessage {
	content, _ := json.Marshal(text)
	return []AgentMessage{{Role: "user", Content: content, User: &agent.UserMessage{Content: text}}}
}
func BuildSummarizationRequest(messages []AgentMessage, customInstructions, previousSummary, recentStateAnchor *string) []AgentMessage {
	var b strings.Builder
	b.WriteString(conversationBlock(messages))
	if previousSummary != nil {
		fmt.Fprintf(&b, "<previous-summary>\n%s\n</previous-summary>\n\n", *previousSummary)
	}
	if recentStateAnchor != nil {
		fmt.Fprintf(&b, "<recent-state-anchor>\nNewest assistant message that stays retained below the summary. The conversation to summarize is older than this anchor; the retained messages below are authoritative, so treat this anchor, not the conversation above, as the current state.\n\n%s\n</recent-state-anchor>\n\n", *recentStateAnchor)
	}
	b.WriteString(BuildSummarizationPrompt(customInstructions, previousSummary))
	return summaryUserRequest(b.String())
}
func SplitSummary(history, turnPrefix string) string {
	return history + "\n\n---\n\n**Turn Context (split turn):**\n\n" + turnPrefix
}
func BuildTurnPrefixRequest(messages []AgentMessage) []AgentMessage {
	return summaryUserRequest(conversationBlock(messages) + TurnPrefixSummarizationPrompt)
}

// SerializeSummaryConversation mirrors the compact, provider-independent history presented to the summarizer.
func SerializeSummaryConversation(messages []AgentMessage) string {
	type messageWire struct {
		Role       string          `json:"role"`
		Content    json.RawMessage `json:"content,omitempty"`
		ToolCallID string          `json:"toolCallId,omitempty"`
		ToolName   string          `json:"toolName,omitempty"`
		IsError    bool            `json:"isError,omitempty"`
		Summary    string          `json:"summary,omitempty"`
	}
	rows := make([]types.AgentMessage, 0, len(messages))
	for _, message := range messages {
		wire := messageWire{Role: message.RoleName(), Content: message.Content}
		if wire.Role == "branchSummary" {
			var summary types.BranchSummaryMessage
			if json.Unmarshal(message.Content, &summary) == nil {
				wire.Summary = summary.Summary
			}
		}
		if message.User != nil {
			wire.Content, _ = json.Marshal(message.User.Content)
		}
		if message.Assistant != nil {
			wire.Content, _ = json.Marshal(message.Assistant.Content)
		}
		if message.ToolResult != nil {
			wire.Content, _ = json.Marshal(message.ToolResult.Content)
			wire.ToolCallID = message.ToolResult.ToolCallID
			wire.ToolName = message.ToolResult.ToolName
			wire.IsError = message.ToolResult.IsError
		}
		raw, err := json.Marshal(wire)
		if err != nil {
			continue
		}
		rows = append(rows, types.AgentMessage{Role: wire.Role, Raw: raw})
	}
	return SerializeConversation(rows)
}

func CompleteSummaryCall(model *types.Model, sessionID string, apiKey *string, headers map[string]string, maxTokens uint64, request []AgentMessage, onDelta SummaryDeltaSink, abort *agent.AbortSignal, failure string) (SummarySlice, error) {
	if model == nil {
		return SummarySlice{}, fmt.Errorf("%s: model is required", failure)
	}
	messages := make([]types.Message, 0, len(request))
	for _, message := range request {
		if message.RoleName() != "user" || message.User == nil {
			continue
		}
		var userText string
		if text, ok := message.User.Content.(string); ok {
			userText = text
		} else {
			content, marshalErr := json.Marshal(message.User.Content)
			if marshalErr != nil {
				continue
			}
			userText = UserText(content)
		}
		messages = append(messages, types.Message{Role: "user", User: &types.UserMessage{Content: types.UserContent{Blocks: []types.UserContentBlock{{Type: "text", Text: userText}}}}})
	}
	system := SummarizationSystemPrompt
	ctx := types.Context{SystemPrompt: &system, Messages: messages}
	transport := types.Transport("sse")
	signal := context.Background()
	if abort != nil {
		signal = abort.Context()
	}
	base := ai.StreamOptions{MaxTokens: &maxTokens, SessionID: &sessionID, APIKey: apiKey, Headers: headers, Transport: &transport, Signal: signal}
	simple := ai.SimpleStreamOptionsFromBase(base)
	simple.Reasoning = types.MinimumReasoning(model)
	var assistant *types.AssistantMessage
	var err error
	if onDelta == nil {
		assistant, err = ai.CompleteSimple(model, &ctx, &simple)
	} else {
		var stream *ai.AssistantMessageEventStream
		stream, err = ai.StreamSimple(model, &ctx, &simple)
		if err == nil {
			for {
				event, ok := stream.NextEvent()
				if !ok {
					break
				}
				ext := ai.AssistantMessageEventExt{Event: event}
				if ext.EventType() == "text_delta" {
					if delta := ext.Delta(); delta != nil {
						onDelta(*delta)
					}
				}
			}
			assistant, err = stream.Wait()
		}
	}
	if err != nil {
		return SummarySlice{}, fmt.Errorf("%s: %w", failure, err)
	}
	if assistant == nil {
		return SummarySlice{}, fmt.Errorf("%s: provider returned no summary", failure)
	}
	truncated := false
	switch assistant.StopReason {
	case types.StopReasonStop:
	case types.StopReasonLength:
		truncated = true
	case types.StopReasonError:
		message := stringValue(assistant.ErrorMessage, "Unknown error")
		if assistant.StopReasonRaw != nil && *assistant.StopReasonRaw == "refusal" {
			return SummarySlice{}, &summaryRefusalError{message: failure + ": " + message}
		}
		return SummarySlice{}, fmt.Errorf("%s: %s", failure, message)
	default:
		return SummarySlice{}, fmt.Errorf("%s: the summary stopped with reason %s", failure, assistant.StopReason)
	}
	texts := make([]string, 0)
	for _, block := range assistant.Content {
		if block.Text != nil {
			texts = append(texts, block.Text.Text)
		}
	}
	summary := strings.Join(texts, "\n")
	if strings.TrimSpace(summary) == "" {
		return SummarySlice{}, fmt.Errorf("%s: the summary was empty", failure)
	}
	usage := assistant.Usage
	return SummarySlice{Summary: summary, Usage: &usage, Truncated: truncated}, nil
}
func stringValue(value *string, fallback string) string {
	if value == nil {
		return fallback
	}
	return *value
}

func SubtractAssistantUsage(total *types.Usage, usage types.Usage) {
	total.Input -= min(total.Input, usage.Input)
	total.Output -= min(total.Output, usage.Output)
	total.CacheRead -= min(total.CacheRead, usage.CacheRead)
	total.CacheWrite -= min(total.CacheWrite, usage.CacheWrite)
	total.TotalTokens -= min(total.TotalTokens, usage.TotalTokens)
	total.Cost.Input = subtractCost(total.Cost.Input, usage.Cost.Input)
	total.Cost.Output = subtractCost(total.Cost.Output, usage.Cost.Output)
	total.Cost.CacheRead = subtractCost(total.Cost.CacheRead, usage.Cost.CacheRead)
	total.Cost.CacheWrite = subtractCost(total.Cost.CacheWrite, usage.Cost.CacheWrite)
	total.Cost.Total = subtractCost(total.Cost.Total, usage.Cost.Total)
}
func subtractCost(total, usage types.JsNumber) types.JsNumber {
	if total <= usage {
		return 0
	}
	return total - usage
}
func SummedUsage(slices []SummarySlice) *types.Usage {
	var total *types.Usage
	for _, slice := range slices {
		if slice.Usage == nil {
			continue
		}
		if total == nil {
			total = &types.Usage{}
		}
		AddAssistantUsage(total, *slice.Usage)
	}
	return total
}
func CompactionEntryFor(result CompactionResult, details CompactionDetails, customInstructions, harnessDigest, fingerprint *string) types.CompactionEntry {
	detailsJSON, _ := json.Marshal(details)
	fromHook := false
	return types.CompactionEntry{Summary: result.Summary, FirstKeptEntryID: result.FirstKeptEntryID, TokensBefore: result.TokensBefore, Details: detailsJSON, FromHook: &fromHook, CustomInstructions: customInstructions, Usage: result.Usage, HarnessDigest: harnessDigest, HarnessStateFingerprint: fingerprint}
}
func FileOpsBlock(readFiles, modifiedFiles []string) string {
	var sections []string
	if len(readFiles) > 0 {
		sections = append(sections, "<read-files>\n"+strings.Join(readFiles, "\n")+"\n</read-files>")
	}
	if len(modifiedFiles) > 0 {
		sections = append(sections, "<modified-files>\n"+strings.Join(modifiedFiles, "\n")+"\n</modified-files>")
	}
	if len(sections) == 0 {
		return ""
	}
	return "\n\n" + strings.Join(sections, "\n\n")
}

func DetailsFor(messages []AgentMessage, entries []FileEntry, previousCompactionIndex *int) CompactionDetails {
	ops := FileOperations{}
	ops.ensure()
	if previousCompactionIndex != nil && *previousCompactionIndex >= 0 && *previousCompactionIndex < len(entries) {
		entry := entries[*previousCompactionIndex]
		if entry.Type == "compaction" {
			fields := entry.Fields.Values
			var fromHook *bool
			_ = json.Unmarshal(fields["fromHook"], &fromHook)
			if fromHook == nil || !*fromHook {
				var prior CompactionDetails
				if json.Unmarshal(fields["details"], &prior) == nil {
					for _, p := range prior.ReadFiles {
						ops.Read[p] = struct{}{}
					}
					for _, p := range prior.ModifiedFiles {
						ops.Edited[p] = struct{}{}
					}
				}
			}
		}
	}
	for _, message := range messages {
		raw, err := json.Marshal(message)
		if err == nil {
			ExtractFileOpsFromMessage(types.AgentMessage{Raw: raw}, &ops)
		}
	}
	read, modified := ComputeFileLists(ops)
	return CompactionDetails{ReadFiles: read, ModifiedFiles: modified}
}
