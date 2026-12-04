package core

import (
	"github.com/csmoke66/beehive/internal/types"
)

// NewSessionOptions controls session identity and parentage when creating a session.
type NewSessionOptions struct {
	ID            *string
	ParentSession *string
	RLMDepth      *uint64
}

// AppendOwnership states whether the caller holds the session lease required to certify a cache update.
type AppendOwnership uint8

const (
	SessionLeaseHeld AppendOwnership = iota
	Unleased
)

// BilledRowSink receives each durable row that bills a model call.
type BilledRowSink func(*BilledRow)

// SessionManager owns one session's append-only transcript and its active-path indexes.
type SessionManager struct {
	sessionID           string
	sessionFile         *string
	sessionDir          string
	cwd                 string
	persist             bool
	flushed             bool
	hasAssistantEntry   bool
	appendOwnership     AppendOwnership
	fileEntries         []types.FileEntry
	window              *WindowedSessionStore
	byID                map[string]int
	labelsByID          map[string]string
	labelTimestampsByID map[string]string
	leafID              *string
	admittedUserRows    []string
	billedRowSink       BilledRowSink
}

// RefineTranscriptParts returns the conversation rows and refinement audit entries in sequence order.
type RefineTranscriptParts struct {
	Messages          []types.AgentMessage
	RefinementHistory []RefinementResult
}
