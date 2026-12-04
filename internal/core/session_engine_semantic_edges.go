package core

import "encoding/json"

const (
	ModelRequestIDHeader        = "X-ACP-Model-Request-ID"
	IdempotencyKeyHeader        = "Idempotency-Key"
	SemanticEdgesLedgerFilename = "semantic-edges.jsonl"
)

type CompactionStatus string

const (
	CompactionCompleted CompactionStatus = "completed"
	CompactionFailed    CompactionStatus = "failed"
	CompactionCancelled CompactionStatus = "cancelled"
)

type ChildCancelledReason string

const (
	ChildCancelledParentDelete ChildCancelledReason = "parent_delete"
	ChildCancelledUserCancel   ChildCancelledReason = "user_cancel"
	ChildCancelledCloseKilled  ChildCancelledReason = "close:killed"
	ChildCancelledUnknown      ChildCancelledReason = "unknown"
)

type SemanticEdgeLedgerEvent struct {
	Type               string               `json:"type"`
	SessionID          string               `json:"session_id,omitempty"`
	ParentSessionID    *string              `json:"parent_session_id,omitempty"`
	SpawnedByRequestID *string              `json:"spawned_by_request_id,omitempty"`
	RequestID          string               `json:"request_id,omitempty"`
	CompactionID       string               `json:"compaction_id,omitempty"`
	Status             CompactionStatus     `json:"status,omitempty"`
	ChildSessionID     string               `json:"child_session_id,omitempty"`
	Reason             ChildCancelledReason `json:"reason,omitempty"`
}

func (e SemanticEdgeLedgerEvent) MarshalJSON() ([]byte, error) {
	type wire SemanticEdgeLedgerEvent
	return json.Marshal(wire(e))
}
