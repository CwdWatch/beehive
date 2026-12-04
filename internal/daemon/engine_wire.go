package daemon

import "encoding/json"

// PromptRequest is the admitted user input and its queue-lane metadata.
type PromptRequest struct {
	Message           string            `json:"message"`
	Source            string            `json:"source"`
	Images            []json.RawMessage `json:"images,omitempty"`
	AgentMessageID    *string           `json:"agentMessageId,omitempty"`
	CustomMessage     json.RawMessage   `json:"customMessage,omitempty"`
	Batch             []PromptBatchRow  `json:"batch,omitempty"`
	StreamingBehavior *string           `json:"streamingBehavior,omitempty"`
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
	Text          string `json:"text"`
	PendingHandle *bool  `json:"-"`
}

// GoalControlRequest carries a goal operation from another session.
type GoalControlRequest struct {
	Operation string          `json:"operation"`
	GoalID    string          `json:"goalId,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// GoalControlOutcome is the result returned to the requesting session.
type GoalControlOutcome struct {
	Applied bool            `json:"applied"`
	State   json.RawMessage `json:"state,omitempty"`
	Error   string          `json:"error,omitempty"`
}

// CompactionRequest specifies custom instructions for a compaction run.
type CompactionRequest struct {
	Instructions *string `json:"instructions,omitempty"`
}

// CompactionRun is the durable result and metadata of a completed compaction.
type CompactionRun struct {
	Entry      json.RawMessage `json:"entry"`
	Result     json.RawMessage `json:"result"`
	DurationMS uint64          `json:"durationMs"`
}

// CompactionOutcome distinguishes successful, skipped, failed, and cancelled runs.
type CompactionOutcome struct {
	Kind    string         `json:"kind"`
	Run     *CompactionRun `json:"run,omitempty"`
	Message string         `json:"message,omitempty"`
}

// BranchSummaryRequest names the branch and context to summarize.
type BranchSummaryRequest struct {
	BranchID     string  `json:"branchId"`
	Instructions *string `json:"instructions,omitempty"`
}

// BranchSummaryRun represents one successful branch summary.
type BranchSummaryRun struct {
	Summary string          `json:"summary"`
	Entry   json.RawMessage `json:"entry"`
}

// SideQuestionRequest asks a separate model turn without changing session history.
type SideQuestionRequest struct {
	Question string            `json:"question"`
	Context  []json.RawMessage `json:"context,omitempty"`
}

const SideQuestionStatusRunning = "running"
const SideQuestionStatusComplete = "complete"
const SideQuestionStatusCancelled = "cancelled"
const SideQuestionStatusError = "error"
