package core

import (
	"encoding/json"
	"math"
	"unicode/utf8"
)

// HistorySummaryCompletionBudget reserves 80% of the configured output budget.
func HistorySummaryCompletionBudget(reserveTokens uint64) uint64 {
	if reserveTokens > math.MaxUint64/4 {
		return math.MaxUint64/5*4 + (math.MaxUint64%5)*4/5
	}
	return reserveTokens * 4 / 5
}

// TurnPrefixSummaryCompletionBudget reserves half the configured output budget.
func TurnPrefixSummaryCompletionBudget(reserveTokens uint64) uint64 { return reserveTokens / 2 }

// SummarizerRequestTokens estimates the user text sent in a summarizer request.
func SummarizerRequestTokens(request []AgentMessage) uint64 {
	var chars uint64
	for _, message := range request {
		if message.RoleName() != "user" {
			continue
		}
		raw := message.Content
		if message.User != nil {
			var err error
			raw, err = json.Marshal(message.User.Content)
			if err != nil {
				continue
			}
		}
		var content any
		if json.Unmarshal(raw, &content) == nil {
			chars += uint64(utf8.RuneCountInString(loopUserText(content)))
		}
	}
	return (chars + 3) / 4
}

// EstimateSummaryRequestTokens measures each exact request body plus system
// prompt and its output budget; the larger concurrent call determines fit.
func EstimateSummaryRequestTokens(history, turnPrefix []AgentMessage, isSplitTurn bool, previousSummary, recentStateAnchor, customInstructions *string, reserveTokens uint64) uint64 {
	systemPromptTokens := uint64((utf8.RuneCountInString(SummarizationSystemPrompt) + 3) / 4)
	var required uint64
	issuesHistoryCall := len(history) > 0 || !isSplitTurn || len(turnPrefix) == 0
	if issuesHistoryCall {
		request := BuildSummarizationRequest(history, customInstructions, previousSummary, recentStateAnchor)
		required = max(required, saturatingAdd(saturatingAdd(systemPromptTokens, SummarizerRequestTokens(request)), HistorySummaryCompletionBudget(reserveTokens)))
	}
	if len(turnPrefix) > 0 {
		request := BuildTurnPrefixRequest(turnPrefix)
		required = max(required, saturatingAdd(saturatingAdd(systemPromptTokens, SummarizerRequestTokens(request)), TurnPrefixSummaryCompletionBudget(reserveTokens)))
	}
	return required
}
