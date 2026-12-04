package core

import "github.com/csmoke66/beehive/internal/types"

// RemoteCompactionInputs provides the live prompt context required by provider-side compaction.
type RemoteCompactionInputs struct {
	SystemPrompt string
	Tools        []types.Tool
}

// RemoteSlice holds a provider compaction payload and any readable summary.
type RemoteSlice struct {
	Remote  types.RemoteCompaction
	Summary *SummarySlice
}
