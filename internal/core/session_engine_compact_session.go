package core

import "github.com/csmoke66/beehive/internal/types"

// CompactOptions controls a session compaction request.
type CompactOptions struct {
	Model              types.Model
	APIKey             *string
	CustomInstructions *string
	Settings           CompactionSettings
	HarnessDigest      any
	Auxiliary          *AuxiliaryModelContext
	SummaryDelta       SummaryDeltaSink
	SemanticEdges      any
	Remote             *RemoteCompactionInputs
}

// CompactRun holds the durable entry and model-visible outcome of compaction.
type CompactRun struct {
	Result       CompactionResult
	Entry        types.CompactionEntry
	DurationMS   uint64
	IPythonState any
}

// CompactOutcome reports whether compaction ran or was skipped.
type CompactOutcome struct {
	Run     *CompactRun
	Skipped string
}

func CompactionRan(run CompactRun) CompactOutcome    { return CompactOutcome{Run: &run} }
func CompactionSkipped(reason string) CompactOutcome { return CompactOutcome{Skipped: reason} }
