package daemon

// AdoptionOutcome records the disposition of one persisted worker during boot.
type AdoptionOutcome uint8

const (
 AdoptionAdoptedLive AdoptionOutcome = iota
 AdoptionRevived
 AdoptionSkippedIdle
 AdoptionStopped
 AdoptionFailed
)

// RecordedProcessAlive treats an unknown process start identity as inconclusive;
// only an observed dead process or a proven start-identity mismatch is stale.
func RecordedProcessAlive(alive *bool, expected, observed *string) bool {
 if alive != nil && !*alive { return false }
 return expected == nil || observed == nil || *expected == *observed
}
