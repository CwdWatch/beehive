package daemon

// AutoCompactionRun records whether a threshold check ran or committed a summary.
type AutoCompactionRun uint8

const (
	AutoCompactionNotDue AutoCompactionRun = iota
	AutoCompactionRan
	AutoCompactionCompacted
	AutoCompactionCancelled
)

// ContinuesThresholdChecks determines whether another threshold check is allowed.
// A failed or skipped attempt suppresses subsequent checks for this turn.
func (r AutoCompactionRun) ContinuesThresholdChecks() bool { return r != AutoCompactionRan }

// AutoCompactionDecision reports whether usage crosses the configured reserve.
func AutoCompactionDecision(contextTokens, contextLimit, reserveTokens uint64) bool {
	if contextLimit == 0 {
		return false
	}
	threshold := contextLimit
	if reserveTokens < contextLimit {
		threshold -= reserveTokens
	} else {
		threshold = 0
	}
	return contextTokens >= threshold
}
