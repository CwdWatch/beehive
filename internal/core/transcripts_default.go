package core

import (
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
)

// DefaultTranscripts opens the transcript store in the configured Beehive home.
func DefaultTranscripts() (*Transcripts, error) {
	home, ok := types.AgentDir()
	if !ok {
		return nil, fmt.Errorf("agent directory not found")
	}
	return TranscriptsForHome(home)
}
