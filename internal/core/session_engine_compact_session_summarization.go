package core

// HistorySummaryCompletionBudget reserves 80% of the configured output budget.
func HistorySummaryCompletionBudget(reserveTokens uint64) uint64 { return reserveTokens * 4 / 5 }

// TurnPrefixSummaryCompletionBudget reserves half the configured output budget.
func TurnPrefixSummaryCompletionBudget(reserveTokens uint64) uint64 { return reserveTokens / 2 }
