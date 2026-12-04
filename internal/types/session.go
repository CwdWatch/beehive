package types

import (
	"encoding/json"
)

type RemoteCompaction struct {
	Provider string          `json:"provider"`
	Model    string          `json:"model"`
	Payload  json.RawMessage `json:"payload"`
}
type CompactionEntry struct {
	Summary                 string            `json:"summary"`
	FirstKeptEntryID        string            `json:"firstKeptEntryId"`
	TokensBefore            uint64            `json:"tokensBefore"`
	Details                 json.RawMessage   `json:"details,omitempty"`
	FromHook                *bool             `json:"fromHook,omitempty"`
	CustomInstructions      *string           `json:"customInstructions,omitempty"`
	Usage                   *Usage            `json:"usage,omitempty"`
	HarnessDigest           *string           `json:"harnessDigest,omitempty"`
	HarnessStateFingerprint *string           `json:"harnessStateFingerprint,omitempty"`
	Remote                  *RemoteCompaction `json:"remote,omitempty"`
}
type GitContext struct {
	RepoURL *string `json:"repoUrl,omitempty"`
	Commit  *string `json:"commit,omitempty"`
	Branch  *string `json:"branch,omitempty"`
}
type SessionHeader struct {
	Version       *uint32       `json:"version,omitempty"`
	ID            string        `json:"id"`
	Timestamp     string        `json:"timestamp"`
	Cwd           string        `json:"cwd"`
	ParentSession *string       `json:"parentSession,omitempty"`
	RlmDepth      *uint64       `json:"rlmDepth,omitempty"`
	Git           *GitContext   `json:"git,omitempty"`
	Rest          OrderedObject `json:"-"`
}
type BranchSummaryEntry struct {
	FromID   string          `json:"fromId"`
	Summary  string          `json:"summary"`
	Details  json.RawMessage `json:"details,omitempty"`
	FromHook *bool           `json:"fromHook,omitempty"`
	Usage    *Usage          `json:"usage,omitempty"`
}
type CustomEntry struct {
	CustomType string          `json:"customType"`
	Data       json.RawMessage `json:"data,omitempty"`
	Rest       OrderedObject   `json:"-"`
}
type SessionStateStatus string

type CustomMessage struct {
	CustomType string        `json:"customType"`
	Content    UserContent   `json:"content"`
	Display    bool          `json:"display"`
	Timestamp  uint64        `json:"timestamp"`
	Rest       OrderedObject `json:"-"`
}
type FileEntry struct {
	Type      string          `json:"type"`
	ID        string          `json:"id,omitempty"`
	ParentID  *string         `json:"parentId,omitempty"`
	Timestamp string          `json:"timestamp,omitempty"`
	Data      json.RawMessage `json:"-"`
	Raw       json.RawMessage `json:"-"`
}
