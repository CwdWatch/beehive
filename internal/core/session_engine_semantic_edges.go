package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

const (
	ModelRequestIDHeader        = "X-ACP-Model-Request-ID"
	IdempotencyKeyHeader        = "Idempotency-Key"
	SemanticEdgesLedgerFilename = "semantic-edges.jsonl"
)

const (
	semanticEventSessionRegistered = "session_registered"
	semanticEventRequestStarted    = "request_started"
	semanticEventRequestFinished   = "request_finished"
	semanticEventRequestFailed     = "request_failed"
	semanticEventCompactionBegun   = "compaction_begun"
	semanticEventCompactionFinish  = "compaction_finished"
	semanticEventChildReturned     = "child_returned"
	semanticEventChildCancelled    = "child_cancelled"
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
	HasCompactionID    bool                 `json:"-"`
	Status             CompactionStatus     `json:"status,omitempty"`
	ChildSessionID     string               `json:"child_session_id,omitempty"`
	Reason             ChildCancelledReason `json:"reason,omitempty"`
}

func (e SemanticEdgeLedgerEvent) MarshalJSON() ([]byte, error) {
	switch e.Type {
	case semanticEventSessionRegistered:
		return json.Marshal(struct {
			Type               string  `json:"type"`
			SessionID          string  `json:"session_id"`
			ParentSessionID    *string `json:"parent_session_id,omitempty"`
			SpawnedByRequestID *string `json:"spawned_by_request_id,omitempty"`
		}{e.Type, e.SessionID, e.ParentSessionID, e.SpawnedByRequestID})
	case semanticEventRequestStarted:
		var compactionID *string
		if e.HasCompactionID || e.CompactionID != "" {
			compactionID = &e.CompactionID
		}
		return json.Marshal(struct {
			Type         string  `json:"type"`
			RequestID    string  `json:"request_id"`
			SessionID    string  `json:"session_id"`
			CompactionID *string `json:"compaction_id,omitempty"`
		}{e.Type, e.RequestID, e.SessionID, compactionID})
	case semanticEventRequestFinished, semanticEventRequestFailed:
		return json.Marshal(struct {
			Type      string `json:"type"`
			RequestID string `json:"request_id"`
		}{e.Type, e.RequestID})
	case semanticEventCompactionBegun:
		return json.Marshal(struct {
			Type         string `json:"type"`
			CompactionID string `json:"compaction_id"`
			SessionID    string `json:"session_id"`
		}{e.Type, e.CompactionID, e.SessionID})
	case semanticEventCompactionFinish:
		return json.Marshal(struct {
			Type         string           `json:"type"`
			CompactionID string           `json:"compaction_id"`
			Status       CompactionStatus `json:"status"`
		}{e.Type, e.CompactionID, e.Status})
	case semanticEventChildReturned:
		return json.Marshal(struct {
			Type           string `json:"type"`
			SessionID      string `json:"session_id"`
			ChildSessionID string `json:"child_session_id"`
			RequestID      string `json:"request_id"`
		}{e.Type, e.SessionID, e.ChildSessionID, e.RequestID})
	case semanticEventChildCancelled:
		return json.Marshal(struct {
			Type           string               `json:"type"`
			SessionID      string               `json:"session_id"`
			ChildSessionID string               `json:"child_session_id"`
			RequestID      string               `json:"request_id"`
			Reason         ChildCancelledReason `json:"reason"`
		}{e.Type, e.SessionID, e.ChildSessionID, e.RequestID, e.Reason})
	default:
		return json.Marshal(struct {
			Type string `json:"type"`
		}{e.Type})
	}
}

func (e *SemanticEdgeLedgerEvent) UnmarshalJSON(data []byte) error {
	var event struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &event); err != nil {
		return err
	}
	if event.Type == "" {
		return fmt.Errorf("semantic-edge event is missing type")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	require := func(keys ...string) error {
		for _, key := range keys {
			value, exists := fields[key]
			if !exists || len(value) == 0 || value[0] != '"' {
				return fmt.Errorf("semantic-edge %s is missing string field %s", event.Type, key)
			}
		}
		return nil
	}
	*e = SemanticEdgeLedgerEvent{Type: event.Type}
	switch event.Type {
	case semanticEventSessionRegistered:
		if err := require("session_id"); err != nil {
			return err
		}
		var value struct {
			SessionID          string  `json:"session_id"`
			ParentSessionID    *string `json:"parent_session_id"`
			SpawnedByRequestID *string `json:"spawned_by_request_id"`
		}
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		e.SessionID, e.ParentSessionID, e.SpawnedByRequestID = value.SessionID, value.ParentSessionID, value.SpawnedByRequestID
	case semanticEventRequestStarted:
		if err := require("request_id", "session_id"); err != nil {
			return err
		}
		var value struct {
			RequestID    string  `json:"request_id"`
			SessionID    string  `json:"session_id"`
			CompactionID *string `json:"compaction_id"`
		}
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		e.RequestID, e.SessionID = value.RequestID, value.SessionID
		if value.CompactionID != nil {
			e.CompactionID, e.HasCompactionID = *value.CompactionID, true
		}
	case semanticEventRequestFinished, semanticEventRequestFailed:
		if err := require("request_id"); err != nil {
			return err
		}
		var value struct {
			RequestID string `json:"request_id"`
		}
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		e.RequestID = value.RequestID
	case semanticEventCompactionBegun:
		if err := require("compaction_id", "session_id"); err != nil {
			return err
		}
		var value struct {
			CompactionID string `json:"compaction_id"`
			SessionID    string `json:"session_id"`
		}
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		e.CompactionID, e.SessionID = value.CompactionID, value.SessionID
	case semanticEventCompactionFinish:
		if err := require("compaction_id", "status"); err != nil {
			return err
		}
		var value struct {
			CompactionID string           `json:"compaction_id"`
			Status       CompactionStatus `json:"status"`
		}
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		if value.Status != CompactionCompleted && value.Status != CompactionFailed && value.Status != CompactionCancelled {
			return fmt.Errorf("unknown compaction status %q", value.Status)
		}
		e.CompactionID, e.Status = value.CompactionID, value.Status
	case semanticEventChildReturned:
		if err := require("session_id", "child_session_id", "request_id"); err != nil {
			return err
		}
		var value struct {
			SessionID      string `json:"session_id"`
			ChildSessionID string `json:"child_session_id"`
			RequestID      string `json:"request_id"`
		}
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		e.SessionID, e.ChildSessionID, e.RequestID = value.SessionID, value.ChildSessionID, value.RequestID
	case semanticEventChildCancelled:
		if err := require("session_id", "child_session_id", "request_id", "reason"); err != nil {
			return err
		}
		var value struct {
			SessionID      string `json:"session_id"`
			ChildSessionID string `json:"child_session_id"`
			RequestID      string `json:"request_id"`
			Reason         string `json:"reason"`
		}
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		e.SessionID, e.ChildSessionID, e.RequestID = value.SessionID, value.ChildSessionID, value.RequestID
		e.Reason = ChildCancelledReason(value.Reason)
		switch e.Reason {
		case ChildCancelledParentDelete, ChildCancelledUserCancel, ChildCancelledCloseKilled:
		default:
			e.Reason = ChildCancelledUnknown
		}
	}
	return nil
}

type SemanticEdgeIdentity struct {
	AgentDir           string
	SessionID          string
	LedgerPath         *string
	ParentSessionID    *string
	SpawnedByRequestID *string
}

type semanticEdgeTurn struct {
	requestID   string
	epoch       uint64
	fingerprint *[32]byte
}

type semanticEdgeRecorderState struct {
	disabled          bool
	epoch             uint64
	lastTurn          *semanticEdgeTurn
	parkedRetry       *semanticEdgeTurn
	openCompactions   map[string]struct{}
	cancelledChildren map[string]struct{}
}

func SemanticEdgeLedgerPath(rlmSessionDir, sessionArtifactDir *string) *string {
	dir := rlmSessionDir
	if dir == nil {
		dir = sessionArtifactDir
	}
	if dir == nil {
		return nil
	}
	path := filepath.Join(*dir, SemanticEdgesLedgerFilename)
	return &path
}

func SemanticEdgeModelRequestHeaders(requestID string) map[string]string {
	return map[string]string{ModelRequestIDHeader: requestID, IdempotencyKeyHeader: requestID}
}

func OpenSemanticEdgeRecorder(identity SemanticEdgeIdentity) *SemanticEdgeRecorder {
	recorder := &SemanticEdgeRecorder{SessionID: identity.SessionID, ledgerPath: identity.LedgerPath, agentDir: identity.AgentDir, state: semanticEdgeRecorderState{openCompactions: map[string]struct{}{}, cancelledChildren: map[string]struct{}{}}}
	recorder.Record = recorder.recordEvent
	existing := []SemanticEdgeLedgerEvent{}
	readFailed := false
	if identity.LedgerPath != nil {
		rows, _, err := readSemanticEdgeLedger(identity.AgentDir, *identity.LedgerPath)
		if err != nil {
			recorder.disable(err)
			readFailed = true
		} else {
			for _, row := range rows {
				var event SemanticEdgeLedgerEvent
				if err := json.Unmarshal(row, &event); err != nil {
					recorder.disable(err)
					readFailed = true
					break
				}
				existing = append(existing, event)
			}
		}
	}
	if readFailed {
		return recorder
	}
	registered := false
	for _, event := range existing {
		if event.Type == semanticEventSessionRegistered && event.SessionID == identity.SessionID {
			registered = true
			break
		}
	}
	if registered {
		for _, event := range existing {
			replaySemanticEdgeEvent(&recorder.state, identity.SessionID, event)
		}
	} else {
		recorder.recordEvent(SemanticEdgeLedgerEvent{Type: semanticEventSessionRegistered, SessionID: identity.SessionID, ParentSessionID: identity.ParentSessionID, SpawnedByRequestID: identity.SpawnedByRequestID})
	}
	return recorder
}

func (recorder *SemanticEdgeRecorder) recordEvent(event SemanticEdgeLedgerEvent) {
	if recorder == nil {
		return
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if recorder.state.disabled {
		return
	}
	if recorder.ledgerPath != nil {
		if err := appendSemanticEdgeLedger(recorder.agentDir, *recorder.ledgerPath, event); err != nil {
			recorder.disableLocked(err)
			return
		}
	}
	replaySemanticEdgeEvent(&recorder.state, recorder.SessionID, event)
}

func (recorder *SemanticEdgeRecorder) disable(err error) {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	recorder.disableLocked(err)
}

func (recorder *SemanticEdgeRecorder) disableLocked(err error) {
	if recorder.state.disabled {
		return
	}
	recorder.state.disabled = true
	recorder.state.lastTurn = nil
	path := "<memory>"
	if recorder.ledgerPath != nil {
		path = *recorder.ledgerPath
	}
	fmt.Fprintf(os.Stderr, "bh-core: semantic-edge ledger disabled at %s: %v\n", path, err)
}

func (recorder *SemanticEdgeRecorder) StartTurnRequest(fingerprint [32]byte) *string {
	if recorder == nil {
		return nil
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if recorder.state.disabled {
		return nil
	}
	epoch := recorder.state.epoch
	requestID := mintSemanticEdgeID()
	if parked := recorder.state.parkedRetry; parked != nil && parked.epoch == epoch && parked.fingerprint != nil && *parked.fingerprint == fingerprint {
		requestID = parked.requestID
		recorder.state.parkedRetry = nil
	}
	event := SemanticEdgeLedgerEvent{Type: semanticEventRequestStarted, RequestID: requestID, SessionID: recorder.SessionID}
	if !recorder.appendLocked(event) {
		return nil
	}
	fingerprintCopy := fingerprint
	recorder.state.lastTurn = &semanticEdgeTurn{requestID: requestID, epoch: recorder.state.epoch, fingerprint: &fingerprintCopy}
	return &requestID
}

func (recorder *SemanticEdgeRecorder) PrepareTurnRetry() {
	if recorder == nil {
		return
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if recorder.state.lastTurn == nil {
		recorder.state.parkedRetry = nil
		return
	}
	copy := *recorder.state.lastTurn
	recorder.state.parkedRetry = &copy
}

func (recorder *SemanticEdgeRecorder) ClearTurnRetry() {
	if recorder == nil {
		return
	}
	recorder.mu.Lock()
	recorder.state.parkedRetry = nil
	recorder.mu.Unlock()
}

func (recorder *SemanticEdgeRecorder) FinishRequest(requestID string) {
	if recorder == nil {
		return
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if turn := recorder.state.lastTurn; turn != nil && turn.requestID == requestID {
		turn.fingerprint = nil
	}
	recorder.appendLocked(SemanticEdgeLedgerEvent{Type: semanticEventRequestFinished, RequestID: requestID})
}

func (recorder *SemanticEdgeRecorder) FailRequest(requestID string) {
	if recorder == nil {
		return
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	recorder.appendLocked(SemanticEdgeLedgerEvent{Type: semanticEventRequestFailed, RequestID: requestID})
}

func (recorder *SemanticEdgeRecorder) LastTurnRequestID() *string {
	if recorder == nil {
		return nil
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if recorder.state.lastTurn == nil {
		return nil
	}
	id := recorder.state.lastTurn.requestID
	return &id
}

func (recorder *SemanticEdgeRecorder) RecordChildReturned(childSessionID string, lastCommittedRequestID *string) {
	if recorder == nil || lastCommittedRequestID == nil {
		return
	}
	recorder.recordEvent(SemanticEdgeLedgerEvent{Type: semanticEventChildReturned, SessionID: recorder.SessionID, ChildSessionID: childSessionID, RequestID: *lastCommittedRequestID})
}

func (recorder *SemanticEdgeRecorder) RecordChildCancelled(childSessionID string, reason ChildCancelledReason) {
	if recorder == nil {
		return
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if recorder.state.lastTurn == nil {
		return
	}
	if _, exists := recorder.state.cancelledChildren[childSessionID]; exists {
		return
	}
	event := SemanticEdgeLedgerEvent{Type: semanticEventChildCancelled, SessionID: recorder.SessionID, ChildSessionID: childSessionID, RequestID: recorder.state.lastTurn.requestID, Reason: reason}
	if recorder.appendLocked(event) {
		recorder.state.cancelledChildren[childSessionID] = struct{}{}
	}
}

func (recorder *SemanticEdgeRecorder) appendLocked(event SemanticEdgeLedgerEvent) bool {
	if recorder.state.disabled {
		return false
	}
	if recorder.ledgerPath != nil {
		if err := appendSemanticEdgeLedger(recorder.agentDir, *recorder.ledgerPath, event); err != nil {
			recorder.disableLocked(err)
			return false
		}
	}
	replaySemanticEdgeEvent(&recorder.state, recorder.SessionID, event)
	return true
}

func mintSemanticEdgeID() string {
	return strings.ReplaceAll(strings.ToLower(uuid.NewString()), "-", "")
}

func LastCommittedRequestID(ledgerPath string) *string {
	return lastCommittedRequestID("", ledgerPath)
}

// LastCommittedRequestID reads a child ledger from the recorder's database.
func (recorder *SemanticEdgeRecorder) LastCommittedRequestID(ledgerPath string) *string {
	return lastCommittedRequestID(recorder.agentDir, ledgerPath)
}

func lastCommittedRequestID(home, ledgerPath string) *string {
	rows, _, err := readSemanticEdgeLedger(home, ledgerPath)
	if err != nil {
		return nil
	}
	events := make([]SemanticEdgeLedgerEvent, 0, len(rows))
	for _, row := range rows {
		var event SemanticEdgeLedgerEvent
		if json.Unmarshal(row, &event) != nil {
			return nil
		}
		events = append(events, event)
	}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type == semanticEventRequestFinished {
			requestID := events[i].RequestID
			return &requestID
		}
	}
	return nil
}

func replaySemanticEdgeEvent(state *semanticEdgeRecorderState, sessionID string, event SemanticEdgeLedgerEvent) {
	switch event.Type {
	case semanticEventRequestStarted:
		if event.SessionID == sessionID && !event.HasCompactionID {
			state.lastTurn = &semanticEdgeTurn{requestID: event.RequestID, epoch: state.epoch}
		}
	case semanticEventCompactionBegun:
		if event.SessionID == sessionID {
			state.openCompactions[event.CompactionID] = struct{}{}
		}
	case semanticEventChildCancelled:
		if event.SessionID == sessionID {
			state.cancelledChildren[event.ChildSessionID] = struct{}{}
		}
	case semanticEventCompactionFinish:
		if _, open := state.openCompactions[event.CompactionID]; open {
			delete(state.openCompactions, event.CompactionID)
			if event.Status == CompactionCompleted {
				state.epoch++
			}
		}
	}
}

func (recorder *SemanticEdgeRecorder) IsDisabled() bool {
	if recorder == nil {
		return true
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	return recorder.state.disabled
}
