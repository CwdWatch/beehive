package core

// ContinuationTrigger distinguishes a natural turn-end consult from a retry of owed work.
type ContinuationTrigger uint8

const (
	ContinuationTriggerTurnEnd ContinuationTrigger = iota
	ContinuationTriggerOwedRetry
)

// GoalContinuationDecision is the result of consulting an active goal at a turn boundary.
type GoalContinuationDecision struct {
	Kind           string
	Message        any
	DropFailedPair bool
}

func GoalNotOwned() GoalContinuationDecision { return GoalContinuationDecision{Kind: "not_owned"} }
func GoalNothingOwed() GoalContinuationDecision {
	return GoalContinuationDecision{Kind: "nothing_owed"}
}
func GoalOwed() GoalContinuationDecision { return GoalContinuationDecision{Kind: "owed"} }
func GoalNotMinted(drop bool) GoalContinuationDecision {
	return GoalContinuationDecision{Kind: "not_minted", DropFailedPair: drop}
}
func GoalMinted(message any, drop bool) GoalContinuationDecision {
	return GoalContinuationDecision{Kind: "minted", Message: message, DropFailedPair: drop}
}
