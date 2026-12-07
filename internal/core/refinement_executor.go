package core

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/types"
)

type RefineOptions struct {
	Global       bool
	Group        bool
	GroupName    *string
	Instructions *string
	RollbackID   *string
}

func (o RefineOptions) RequestedScope() HarnessScope {
	if o.Group {
		return HarnessScopeGroup
	}
	if o.Global {
		return HarnessScopeGlobal
	}
	return HarnessScopeLocal
}

type RefinementPlan struct {
	Proposal      RefinementProposal
	ID            string
	RollbackOf    *string
	RollbackScope *HarnessScope
}
type AutoRefineReview struct {
	ShouldRefine bool    `json:"shouldRefine"`
	Rationale    string  `json:"rationale"`
	Instructions *string `json:"instructions,omitempty"`
}
type AutoRefineReviewContext struct {
	Reason               string
	TurnsSinceLastReview uint32
}

func GenerateRefinementID() string {
	return "refine_" + strings.ReplaceAll(time.Now().UTC().Format("20060102150405.000"), ".", "")
}

func OverviewForPrompt(s *HarnessState) string {
	var b strings.Builder
	for _, kind := range REFINEMENT_KINDS {
		rows := s.Entries[RefinementKind(kind)]
		fmt.Fprintf(&b, "%s: %d\n", kind, len(rows))
		ids := make([]string, 0, len(rows))
		for id := range rows {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for i, id := range ids {
			if i >= 40 {
				fmt.Fprintf(&b, "- +%d more %s entries\n", len(ids)-40, kind)
				break
			}
			entry := rows[id]
			scope := "global"
			if entry.Scope != nil {
				scope = string(*entry.Scope)
			}
			content := truncateRunes(strings.Join(strings.Fields(entry.Content), " "), 240)
			reference := ""
			arguments := ""
			if entry.Kind == RefinementKindSkill && len(entry.Reference) > 0 {
				if encoded, err := json.Marshal(entry.Reference); err == nil {
					reference = " ref=" + truncateRunes(string(encoded), 240)
				}
			}
			if entry.Kind == RefinementKindSkill && len(entry.Arguments) > 0 {
				if encoded, err := json.Marshal(entry.Arguments); err == nil {
					arguments = " args=" + truncateRunes(string(encoded), 240)
				}
			}
			fmt.Fprintf(&b, "- [%s:%s] %s (%s, v%d)%s%s: %s\n", scope, entry.ID, entry.Title, entry.Path, entry.Version, reference, arguments, content)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func truncateRunes(value string, max int) string {
	runes := []rune(value)
	if len(runes) > max {
		return string(runes[:max])
	}
	return value
}

func HistoryForPrompt(history []RefinementResult) string {
	if len(history) == 0 {
		return "No prior refinement history."
	}
	if len(history) > 20 {
		history = history[len(history)-20:]
	}
	var b strings.Builder
	for _, result := range history {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		edits := make([]string, 0, len(result.AppliedEdits))
		for _, edit := range result.AppliedEdits {
			status := "failed"
			if edit.Applied {
				status = "applied"
			}
			edits = append(edits, fmt.Sprintf("%s %s %s:%s", status, edit.Action, edit.Kind, edit.ID))
		}
		rollback := ""
		if result.RollbackOf != nil {
			rollback = " rollbackOf=" + *result.RollbackOf
		}
		fmt.Fprintf(&b, "[%s]%s %s\n%s\nExpected outcome: %s", result.ID, rollback, result.Summary, strings.Join(edits, ", "), result.ExpectedOutcome)
	}
	return b.String()
}

func ApplyRefinementPlan(s *HarnessState, p RefinementPlan, o RefineOptions, baseline *HarnessState, factoryEnabled bool) RefinementResult {
	scope := o.RequestedScope()
	if p.RollbackScope != nil {
		scope = *p.RollbackScope
	}
	return ApplyRefinementProposal(s, p.Proposal, ApplyOptions{ID: p.ID, RollbackOf: p.RollbackOf, Scope: &scope, BaselineState: baseline, FactoryEnabled: factoryEnabled})
}

// RefinerFn calls a model with the supplied system prompt and user prompt.
type RefinerFn func(types.Model, string, string) (types.AssistantMessage, error)

func PlanRefinement(messages []types.AgentMessage, state *HarnessState, history []RefinementResult, model types.Model, options RefineOptions, refineCall RefinerFn) (RefinementPlan, error) {
	id := GenerateRefinementID()
	if options.RollbackID != nil {
		var target *RefinementResult
		for i := range history {
			if history[i].ID == *options.RollbackID {
				target = &history[i]
				break
			}
		}
		if target == nil {
			return RefinementPlan{}, fmt.Errorf("Refinement %s not found", *options.RollbackID)
		}
		scope := InferRefinementResultScope(*target)
		if scope == nil {
			fallback := options.RequestedScope()
			scope = &fallback
		}
		rollbackOf := target.ID
		return RefinementPlan{Proposal: RollbackProposal(*target), ID: id, RollbackOf: &rollbackOf, RollbackScope: scope}, nil
	}

	conversation := conversationText(messages, 80_000)
	groupLabel := "this session's group"
	if options.GroupName != nil {
		groupLabel = *options.GroupName
	}
	var scopeInstruction string
	switch options.RequestedScope() {
	case HarnessScopeGlobal:
		scopeInstruction = "Requested refinement scope: global. Only propose stable cross-session continual harness edits, durable user preferences, reusable skills/subagents, or facts about the tools and environment that should affect future Beehive sessions on any project. Do not persist session-only progress, temporary blockers, or current-run coordination globally. Lessons specific to one project belong in the group scope when the session has a group."
	case HarnessScopeGroup:
		scopeInstruction = fmt.Sprintf("Requested refinement scope: group (%s). Group entries are shared by every session in the group. Propose stable lessons, preferences, skills, and subagents specific to that group's project or work. Do not persist session-only progress or temporary blockers, and do not propose update or delete edits for global or local entries; they are read-only context.", groupLabel)
	case HarnessScopeLocal:
		if options.GroupName != nil {
			scopeInstruction = fmt.Sprintf("Requested refinement scope: local. Prefer local continual harness edits for current task progress, temporary blockers, current-run coordination, and facts that are not clearly reusable across sessions. Global and group (%q) entries in the overview are read-only context: do not propose update or delete edits for them; create a local entry instead if an override is needed.", *options.GroupName)
		} else {
			scopeInstruction = "Requested refinement scope: local. Prefer local continual harness edits for current task progress, temporary blockers, current-run coordination, and project facts that are not clearly reusable across Beehive sessions. Global entries in the overview are read-only context: do not propose update or delete edits for them; create a local entry instead if an override is needed."
		}
	}
	buildPrompt := func(text string) string {
		sections := []string{
			"<current_harness_state>\n" + OverviewForPrompt(state) + "\n</current_harness_state>",
			"<refinement_history>\n" + HistoryForPrompt(history) + "\n</refinement_history>",
			"<conversation>\n" + text + "\n</conversation>",
			"<scope_policy>\n" + scopeInstruction + "\n</scope_policy>",
		}
		if options.Instructions != nil {
			sections = append(sections, "<user_refine_instructions>\n"+*options.Instructions+"\n</user_refine_instructions>")
		}
		sections = append(sections, "Return only JSON edits. If no useful edit is justified, return an empty edits array with a rationale.")
		return strings.Join(sections, "\n\n")
	}
	requestMaxTokens, userPrompt, err := RefinementRequest(model, REFINEMENT_SYSTEM_PROMPT, conversation, buildPrompt, REFINEMENT_MAX_OUTPUT_TOKENS)
	if err != nil {
		return RefinementPlan{}, err
	}
	requestModel := model
	if requestMaxTokens < REFINEMENT_MAX_OUTPUT_TOKENS {
		requestModel.MaxTokens = requestMaxTokens
	} else {
		requestModel.MaxTokens = REFINEMENT_MAX_OUTPUT_TOKENS
	}
	reply, err := refineCall(requestModel, REFINEMENT_SYSTEM_PROMPT, userPrompt)
	if err != nil {
		return RefinementPlan{}, err
	}
	text, err := replyText(reply, requestModel.MaxTokens, "Refinement failed")
	if err != nil {
		return RefinementPlan{}, err
	}
	proposal, err := ParseProposal(text)
	if err != nil {
		return RefinementPlan{}, err
	}
	return RefinementPlan{Proposal: proposal, ID: id}, nil
}

func RefinementRequest(model types.Model, systemPrompt, conversation string, buildPrompt func(string) string, outputReserve uint64) (uint64, string, error) {
	systemReserve := uint64(len(systemPrompt)) + REFINEMENT_CONTEXT_OVERHEAD_TOKENS
	reserve := model.MaxTokens
	if reserve > outputReserve {
		reserve = outputReserve
	}
	if half := model.ContextWindow / 2; reserve > half {
		reserve = half
	}
	inputBudget := uint64(0)
	if reserve <= model.ContextWindow {
		inputBudget = model.ContextWindow - reserve
	}
	userPrompt := buildPrompt(conversation)
	fits := func(prompt string) bool {
		return systemReserve <= inputBudget && uint64(len(prompt)) <= inputBudget-systemReserve
	}
	if !fits(userPrompt) && conversation != "" {
		promptForLength := func(length int) string {
			start := len(conversation) - length
			for start < len(conversation) && !utf8.RuneStart(conversation[start]) {
				start++
			}
			return buildPrompt("[Earlier conversation omitted to fit the model context.]\n" + conversation[start:])
		}
		low, high := 0, len(conversation)
		for low < high {
			length := (low + high + 1) / 2
			if fits(promptForLength(length)) {
				low = length
			} else {
				high = length - 1
			}
		}
		userPrompt = promptForLength(low)
	}
	reserved := systemReserve + uint64(len(userPrompt))
	maxTokens := uint64(0)
	if reserved <= model.ContextWindow {
		maxTokens = model.ContextWindow - reserved
	}
	if maxTokens > model.MaxTokens {
		maxTokens = model.MaxTokens
	}
	if maxTokens == 0 {
		return 0, "", fmt.Errorf("Refinement prompt leaves no room for output in the model's context window; retry with a smaller request.")
	}
	return maxTokens, userPrompt, nil
}

func conversationText(messages []types.AgentMessage, cap int) string {
	rows := make([]AgentMessage, len(messages))
	for i, message := range messages {
		_ = json.Unmarshal(message.Raw, &rows[i])
	}
	mask := LoopReleaseMask(rows)
	projected := make([]types.AgentMessage, 0, len(messages))
	for i, message := range messages {
		switch releaseEffect(mask, i) {
		case ReleaseEffectOmit:
			continue
		case ReleaseEffectBody:
			obj := decodeMessage(message)
			obj["content"], _ = json.Marshal([]map[string]string{{"type": "text", "text": RELEASED_TOOL_OUTPUT_PLACEHOLDER}})
			delete(obj, "details")
			message.Raw, _ = json.Marshal(obj)
		case ReleaseEffectKeep:
		}
		projected = append(projected, message)
	}
	serialized := SerializeConversation(projected)
	runes := []rune(serialized)
	if len(runes) > cap {
		return string(runes[len(runes)-cap:])
	}
	return serialized
}

func replyText(reply types.AssistantMessage, maxTokens uint64, failure string) (string, error) {
	switch reply.StopReason {
	case types.StopReasonLength:
		return "", fmt.Errorf("%s: the model hit its output limit (%d tokens, %s/%s)", failure, maxTokens, reply.Provider, reply.Model)
	case types.StopReasonError:
		message := "Unknown error"
		if reply.ErrorMessage != nil {
			message = *reply.ErrorMessage
		}
		return "", fmt.Errorf("%s: %s", failure, message)
	case types.StopReasonStop, types.StopReasonToolUse, types.StopReasonAborted:
	default:
		return "", fmt.Errorf("%s: unknown stop reason %q", failure, reply.StopReason)
	}
	var text []string
	for _, block := range reply.Content {
		if block.Type == "text" && block.Text != nil {
			text = append(text, block.Text.Text)
		}
	}
	return strings.Join(text, "\n"), nil
}

func ReviewAutoRefine(messages []types.AgentMessage, state *HarnessState, history []RefinementResult, model types.Model, context AutoRefineReviewContext, reviewCall RefinerFn) (AutoRefineReview, error) {
	conversation := conversationText(messages, 40_000)
	buildPrompt := func(text string) string {
		return strings.Join([]string{
			fmt.Sprintf("<trigger>\n%s; %d assistant turns since last auto-refine review\n</trigger>", context.Reason, context.TurnsSinceLastReview),
			"<current_harness_state>\n" + OverviewForPrompt(state) + "\n</current_harness_state>",
			"<refinement_history>\n" + HistoryForPrompt(history) + "\n</refinement_history>",
			"<conversation>\n" + text + "\n</conversation>",
			"Return shouldRefine=true when the trajectory contains evidence useful to this session's future turns. Prefer local harness edits for current task progress, temporary blockers, and current-run coordination. Ask for global refinement only for durable cross-session lessons or explicitly project-qualified lessons likely to be reused in future sessions.",
		}, "\n\n")
	}
	requestMaxTokens, userPrompt, err := RefinementRequest(model, AUTO_REFINE_REVIEW_SYSTEM_PROMPT, conversation, buildPrompt, AUTO_REFINE_REVIEW_MAX_OUTPUT_TOKENS)
	if err != nil {
		return AutoRefineReview{}, err
	}
	requestModel := model
	requestModel.MaxTokens = requestMaxTokens
	if requestModel.MaxTokens > AUTO_REFINE_REVIEW_MAX_OUTPUT_TOKENS {
		requestModel.MaxTokens = AUTO_REFINE_REVIEW_MAX_OUTPUT_TOKENS
	}
	reply, err := reviewCall(requestModel, AUTO_REFINE_REVIEW_SYSTEM_PROMPT, userPrompt)
	if err != nil {
		return AutoRefineReview{}, err
	}
	text, err := replyText(reply, requestModel.MaxTokens, "Auto-refine review failed")
	if err != nil {
		return AutoRefineReview{}, err
	}
	return parseAutoRefineReview(text)
}

func parseAutoRefineReview(text string) (AutoRefineReview, error) {
	object, err := ExtractJSONObject(text)
	if err != nil {
		return AutoRefineReview{}, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(object, &fields); err != nil {
		return AutoRefineReview{}, err
	}
	var review AutoRefineReview
	_ = json.Unmarshal(fields["shouldRefine"], &review.ShouldRefine)
	var rationale *string
	if err := json.Unmarshal(fields["rationale"], &rationale); err == nil && rationale != nil {
		review.Rationale = *rationale
	} else {
		review.Rationale = "No rationale provided."
	}
	if err := json.Unmarshal(fields["instructions"], &review.Instructions); err != nil {
		review.Instructions = nil
	}
	return review, nil
}
