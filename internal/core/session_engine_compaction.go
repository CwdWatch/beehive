package core

import "github.com/csmoke66/beehive/internal/types"

const DefaultReserveTokens uint64 = 16384
const DefaultKeepRecentTokens uint64 = 20000

// CompactionSettings defines compaction thresholds.
type CompactionSettings struct {
	Enabled          bool
	ReserveTokens    uint64
	KeepRecentTokens uint64
}

func DefaultCompactionSettings() CompactionSettings {
	return CompactionSettings{Enabled: true, ReserveTokens: DefaultReserveTokens, KeepRecentTokens: DefaultKeepRecentTokens}
}

// CalculateContextTokens returns the provider's measured input total, or its component sum.
func CalculateContextTokens(usage types.Usage) uint64 {
	if usage.TotalTokens > 0 {
		return usage.TotalTokens
	}
	return usage.Input + usage.Output + usage.CacheRead + usage.CacheWrite
}

// ContextTokensEstimate records the context estimate and usage anchor.
type ContextTokensEstimate struct {
	Tokens         uint64
	LastUsageIndex *int
}

// CutPointResult records a retained cut boundary.
type CutPointResult struct {
	FirstKeptEntryIndex int
	TurnStartIndex      *int
	IsSplitTurn         bool
}
