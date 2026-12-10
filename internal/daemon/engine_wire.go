package daemon

import (
	"encoding/json"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/types"
)

// PromptRequest is the admitted user input and its queue-lane metadata.
type PromptRequest struct {
	Message             string            `json:"message"`
	Source              string            `json:"source"`
	Images              []json.RawMessage `json:"images,omitempty"`
	AgentMessageID      *string           `json:"agentMessageId,omitempty"`
	CustomMessage       json.RawMessage   `json:"customMessage,omitempty"`
	Batch               []PromptBatchRow  `json:"batch,omitempty"`
	ParkedRows          []json.RawMessage `json:"parkedRows,omitempty"`
	StreamingBehavior   *string           `json:"streamingBehavior,omitempty"`
	SkipPromptTemplates bool              `json:"skipPromptTemplates,omitempty"`
}
type PromptBatchRow struct {
	Text   string            `json:"text"`
	Images []json.RawMessage `json:"images,omitempty"`
}

// EngineEvent is the event envelope emitted by an engine run.
type EngineEvent struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// AssistantSnapshot contains the current streamed assistant representation.
type AssistantSnapshot struct {
	Wire json.RawMessage `json:"wire,omitempty"`
	Loop json.RawMessage `json:"loop,omitempty"`
}

// IntoWire returns the already-serialized session message, or nil when the loop value cannot be serialized.
func (s AssistantSnapshot) IntoWire() json.RawMessage {
	if len(s.Wire) != 0 {
		if !json.Valid(s.Wire) {
			return nil
		}
		return append(json.RawMessage(nil), s.Wire...)
	}
	if len(s.Loop) == 0 || !json.Valid(s.Loop) {
		return nil
	}
	return append(json.RawMessage(nil), s.Loop...)
}

// EngineEventValue encodes the event envelope while preserving nested wire values.
func EngineEventValue(kind string, payload any) (EngineEvent, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return EngineEvent{}, err
	}
	return EngineEvent{Type: kind, Payload: b}, nil
}

// GoalContinuation is one queued prompt minted from the goal state.
type GoalContinuation struct {
	Request       PromptRequest   `json:"request"`
	GoalUpdate    json.RawMessage `json:"goalUpdate,omitempty"`
	PendingHandle *atomic.Bool    `json:"-"`
	Rollback      func() error    `json:"-"`
	DeferRollback func()          `json:"-"`
}

// GoalControlRequest carries one goal operation to the session engine.
type GoalControlRequest struct {
	Operation   string  `json:"operation"`
	Objective   *string `json:"objective,omitempty"`
	TokenBudget *uint64 `json:"tokenBudget,omitempty"`
}

// GoalControlOutcome contains the command response and optional updated goal.
type GoalControlOutcome struct {
	Response   json.RawMessage  `json:"response"`
	GoalUpdate *json.RawMessage `json:"goalUpdate,omitempty"`
}

// CompactionRequest specifies custom instructions for a compaction run.
type CompactionRequest struct {
	CustomInstructions *string      `json:"customInstructions,omitempty"`
	Model              *types.Model `json:"-"`
	APIKey             *string      `json:"-"`
}

// CompactionRun is the durable result and metadata of a completed compaction.
type CompactionRun struct {
	Result       json.RawMessage `json:"result"`
	Usage        json.RawMessage `json:"usage,omitempty"`
	Entry        json.RawMessage `json:"entry"`
	IpythonState json.RawMessage `json:"ipythonState,omitempty"`
	DurationMS   uint64          `json:"durationMs"`
}

// CompactionOutcome distinguishes successful, skipped, failed, and cancelled runs.
type CompactionOutcome struct {
	Kind    string         `json:"kind"`
	Run     *CompactionRun `json:"run,omitempty"`
	Message string         `json:"message,omitempty"`
	Error   string         `json:"error,omitempty"`
}

// BranchSummaryRequest names the branch and context to summarize.
type BranchSummaryRequest struct {
	Entries             []json.RawMessage `json:"entries"`
	CustomInstructions  *string           `json:"customInstructions,omitempty"`
	ReplaceInstructions bool              `json:"replaceInstructions,omitempty"`
	SessionID           string            `json:"sessionId"`
}

// BranchSummaryOutcome represents a completed, failed, or cancelled branch summary.
type BranchSummaryOutcome struct {
	Kind  string            `json:"kind"`
	Run   *BranchSummaryRun `json:"run,omitempty"`
	Error string            `json:"error,omitempty"`
}

// BranchSummaryRun represents one successful branch summary.
type BranchSummaryRun struct {
	Summary string          `json:"summary"`
	Usage   json.RawMessage `json:"usage,omitempty"`
	Details json.RawMessage `json:"details,omitempty"`
	Model   []string        `json:"model,omitempty"`
	Entry   json.RawMessage `json:"entry,omitempty"`
}

// SideQuestionRequest asks a separate model turn without changing session history.
type SideQuestionRequest struct {
	ID            string             `json:"id"`
	Question      string             `json:"question"`
	PreviousTurns []SideQuestionTurn `json:"previousTurns,omitempty"`
}
type SideQuestionTurn struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

const SideQuestionStatusRunning = "running"
const SideQuestionStatusComplete = "complete"
const SideQuestionStatusCancelled = "cancelled"
const SideQuestionStatusError = "error"

// SideQuestionOutcomeKind identifies how one side-question run ended.
type SideQuestionOutcomeKind uint8

const (
	SideQuestionOutcomeComplete SideQuestionOutcomeKind = iota
	SideQuestionOutcomeAborted
	SideQuestionOutcomeFailed
)

// SideQuestionOutcome is the terminal state and partial answer of one side-question run.
type SideQuestionOutcome struct {
	Kind        SideQuestionOutcomeKind
	AnswerText  string
	FailureText string
}

// Answer returns the final or partial answer emitted by the run.
func (o SideQuestionOutcome) Answer() string { return o.AnswerText }

// ErrorMessage returns the failure text only for a failed run.
func (o SideQuestionOutcome) ErrorMessage() *string {
	if o.Kind != SideQuestionOutcomeFailed {
		return nil
	}
	return &o.FailureText
}

// StatusString maps the terminal outcome to its wire status.
func (o SideQuestionOutcome) StatusString() string {
	switch o.Kind {
	case SideQuestionOutcomeComplete:
		return SideQuestionStatusComplete
	case SideQuestionOutcomeAborted:
		return SideQuestionStatusCancelled
	case SideQuestionOutcomeFailed:
		return SideQuestionStatusError
	default:
		return ""
	}
}

// RlmSessionIdentity carries recursion and durable child provenance into a worker.
type RlmSessionIdentity struct {
	RLMDepth      uint32               `json:"rlmDepth"`
	RLMMaxDepth   *uint32              `json:"rlmMaxDepth,omitempty"`
	CWD           *string              `json:"cwd,omitempty"`
	SessionID     *string              `json:"sessionId,omitempty"`
	SessionFile   *string              `json:"sessionFile,omitempty"`
	Thinking      *string              `json:"thinking,omitempty"`
	ChildScript   *string              `json:"childScript,omitempty"`
	SemanticSpawn *SemanticSpawnOrigin `json:"semanticSpawn,omitempty"`
	FactoryChild  bool                 `json:"factoryChild,omitempty"`
}
type SemanticSpawnOrigin struct {
	ParentSessionID    *string `json:"parentSessionId,omitempty"`
	SpawnedByRequestID *string `json:"spawnedByRequestId,omitempty"`
}

// EmptyResourceSnapshot returns the same empty category structure as a built session.
func EmptyResourceSnapshot() map[string]any {
	return map[string]any{"contextFiles": []any{}, "skills": []any{}, "prompts": []any{}, "diagnostics": map[string]any{"skills": []any{}, "prompts": []any{}}}
}

// SideQuestionEventValue serializes a status update and omits absent errors.
func SideQuestionEventValue(request SideQuestionRequest, answer, status string, errorMessage *string) map[string]any {
	e := map[string]any{"id": request.ID, "question": request.Question, "answer": answer, "status": status}
	if errorMessage != nil {
		e["errorMessage"] = *errorMessage
	}
	return e
}
