package core

import (
	"github.com/csmoke66/beehive/internal/types"
	"strings"
)

// CompactionDetails contains file activity discovered during summarization.
type CompactionDetails struct {
	ReadFiles     []string
	ModifiedFiles []string
}

// CompactionResult is the summary and retained boundary produced by a run.
type CompactionResult struct {
	Summary          string
	FirstKeptEntryID string
	TokensBefore     uint64
	Usage            *types.Usage
}

// SummarySlice is one summarizer call's output and billing metadata.
type SummarySlice struct {
	Summary   string
	Usage     *types.Usage
	Truncated bool
}

const NoPriorHistory = "No prior history."

type SummaryDeltaSink func(string)

// SplitSummary combines the history and oversized-turn prefix summaries.
func SplitSummary(history, turnPrefix string) string { return history + "\n\n---\n\n" + turnPrefix }

// FileOpsBlock renders the files accessed during the summarized work.
func FileOpsBlock(readFiles, modifiedFiles []string) string {
	var b strings.Builder
	if len(readFiles) > 0 {
		b.WriteString("Read files: ")
		b.WriteString(strings.Join(readFiles, ", "))
		b.WriteByte('\n')
	}
	if len(modifiedFiles) > 0 {
		b.WriteString("Modified files: ")
		b.WriteString(strings.Join(modifiedFiles, ", "))
		b.WriteByte('\n')
	}
	return b.String()
}
