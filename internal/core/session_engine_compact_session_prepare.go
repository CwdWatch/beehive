package core

import "github.com/csmoke66/beehive/internal/types"

// CompactSkip identifies why compaction preparation could not proceed.
type CompactSkip uint8

const (
	CompactSkipAlreadyCompacted CompactSkip = iota
	CompactSkipTooShort
)

func (s CompactSkip) UserMessage() string {
	if s == CompactSkipAlreadyCompacted {
		return "Already compacted"
	}
	return "Session is too short to compact — try again once it grows"
}
func (s CompactSkip) RequestReason() string {
	if s == CompactSkipAlreadyCompacted {
		return "already compacted"
	}
	return "session is too short to compact"
}

// CompactionPreparation contains the resolved cut and iterative summary anchors.
type CompactionPreparation struct {
	Cut                CutPointResult
	BoundaryStart      int
	PreviousSummary    *string
	PreviousCompaction *types.CompactionEntry
	RecentStateAnchor  *string
}
