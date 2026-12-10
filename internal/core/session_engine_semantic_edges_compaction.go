package core

import "sync"

// SemanticEdgeRecorder emits semantic request and compaction events to the session ledger.
type SemanticEdgeRecorder struct {
	SessionID  string
	Record     func(SemanticEdgeLedgerEvent)
	ledgerPath *string
	agentDir   string
	mu         sync.Mutex
	state      semanticEdgeRecorderState
}

// BeginCompaction starts a compaction and returns its lifecycle guard.
func (recorder *SemanticEdgeRecorder) BeginCompaction() *SemanticCompaction {
	if recorder == nil {
		return nil
	}
	return beginSemanticCompaction(recorder.SessionID, recorder, recorder.Record)
}

type SemanticCompaction struct {
	ID        string
	mu        sync.Mutex
	open      []string
	finished  bool
	sessionID string
	recorder  *SemanticEdgeRecorder
	record    func(SemanticEdgeLedgerEvent)
}

// NewSemanticCompaction creates a compaction guard for callers that provide an event sink.
func NewSemanticCompaction(sessionID string, record func(SemanticEdgeLedgerEvent)) *SemanticCompaction {
	return beginSemanticCompaction(sessionID, nil, record)
}

func beginSemanticCompaction(sessionID string, recorder *SemanticEdgeRecorder, record func(SemanticEdgeLedgerEvent)) *SemanticCompaction {
	compaction := &SemanticCompaction{ID: mintSemanticEdgeID(), sessionID: sessionID, recorder: recorder, record: record}
	compaction.append(SemanticEdgeLedgerEvent{Type: semanticEventCompactionBegun, CompactionID: compaction.ID, SessionID: sessionID})
	return compaction
}

// StartSlice records a summary request. An empty ID means ledger recording is disabled.
func (compaction *SemanticCompaction) StartSlice(sessionID string) string {
	if compaction == nil {
		return ""
	}
	compaction.mu.Lock()
	defer compaction.mu.Unlock()
	if compaction.finished {
		return ""
	}
	if sessionID == "" {
		sessionID = compaction.sessionID
	}
	requestID := mintSemanticEdgeID()
	if !compaction.append(SemanticEdgeLedgerEvent{Type: semanticEventRequestStarted, RequestID: requestID, SessionID: sessionID, CompactionID: compaction.ID}) {
		return ""
	}
	compaction.open = append(compaction.open, requestID)
	return requestID
}

// SliceFailed settles a failed summary request immediately.
func (compaction *SemanticCompaction) SliceFailed(requestID string) {
	if compaction == nil {
		return
	}
	compaction.mu.Lock()
	defer compaction.mu.Unlock()
	compaction.removeOpen(requestID)
	compaction.append(SemanticEdgeLedgerEvent{Type: semanticEventRequestFailed, RequestID: requestID})
}

// SliceResolved moves a completed request to the end of the commit order.
func (compaction *SemanticCompaction) SliceResolved(requestID string) {
	if compaction == nil {
		return
	}
	compaction.mu.Lock()
	defer compaction.mu.Unlock()
	for i, openID := range compaction.open {
		if openID == requestID {
			compaction.open = append(compaction.open[:i], compaction.open[i+1:]...)
			compaction.open = append(compaction.open, requestID)
			return
		}
	}
}

func (compaction *SemanticCompaction) Commit() { compaction.finish(CompactionCompleted) }
func (compaction *SemanticCompaction) Cancel() { compaction.finish(CompactionCancelled) }
func (compaction *SemanticCompaction) Fail()   { compaction.finish(CompactionFailed) }

func (compaction *SemanticCompaction) finish(status CompactionStatus) {
	if compaction == nil {
		return
	}
	compaction.mu.Lock()
	defer compaction.mu.Unlock()
	if compaction.finished {
		return
	}
	compaction.finished = true
	for _, requestID := range compaction.open {
		compaction.append(SemanticEdgeLedgerEvent{Type: semanticEventRequestFinished, RequestID: requestID})
	}
	compaction.open = nil
	compaction.append(SemanticEdgeLedgerEvent{Type: semanticEventCompactionFinish, CompactionID: compaction.ID, Status: status})
}

func (compaction *SemanticCompaction) removeOpen(requestID string) {
	open := compaction.open[:0]
	for _, openID := range compaction.open {
		if openID != requestID {
			open = append(open, openID)
		}
	}
	compaction.open = open
}

func (compaction *SemanticCompaction) append(event SemanticEdgeLedgerEvent) bool {
	if compaction.recorder != nil {
		if compaction.recorder.IsDisabled() {
			return false
		}
		if compaction.record == nil {
			return false
		}
		compaction.record(event)
		return !compaction.recorder.IsDisabled()
	}
	if compaction.record == nil {
		return false
	}
	compaction.record(event)
	return true
}
