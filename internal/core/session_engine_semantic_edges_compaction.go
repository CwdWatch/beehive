package core

import (
	"fmt"
	"sync"
	"sync/atomic"
)

var semanticCompactionSequence atomic.Uint64

// SemanticEdgeRecorder emits the compaction lifecycle to the session ledger.
type SemanticEdgeRecorder struct {
	SessionID  string
	Record     func(SemanticEdgeLedgerEvent)
	ledgerPath *string
	mu         sync.Mutex
	state      semanticEdgeRecorderState
}

func (recorder *SemanticEdgeRecorder) BeginCompaction() *SemanticCompaction {
	if recorder == nil {
		return nil
	}
	return NewSemanticCompaction(recorder.SessionID, recorder.Record)
}

type SemanticCompaction struct {
	ID       string
	mu       sync.Mutex
	open     []string
	finished bool
	record   func(SemanticEdgeLedgerEvent)
}

func NewSemanticCompaction(sessionID string, record func(SemanticEdgeLedgerEvent)) *SemanticCompaction {
	id := fmt.Sprintf("semantic-%d", semanticCompactionSequence.Add(1))
	if record != nil {
		record(SemanticEdgeLedgerEvent{Type: "compaction_begun", CompactionID: id, SessionID: sessionID})
	}
	return &SemanticCompaction{ID: id, record: record}
}
func (c *SemanticCompaction) StartSlice(sessionID string) string {
	id := fmt.Sprintf("semantic-%d", semanticCompactionSequence.Add(1))
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.finished {
		return ""
	}
	c.open = append(c.open, id)
	if c.record != nil {
		c.record(SemanticEdgeLedgerEvent{Type: "request_started", RequestID: id, SessionID: sessionID, CompactionID: c.ID})
	}
	return id
}
func (c *SemanticCompaction) SliceFailed(id string) { c.settleSlice(id, "request_failed") }
func (c *SemanticCompaction) SliceResolved(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, v := range c.open {
		if v == id {
			c.open = append(c.open[:i], c.open[i+1:]...)
			c.open = append(c.open, id)
			return
		}
	}
}
func (c *SemanticCompaction) Commit() { c.finish("completed") }
func (c *SemanticCompaction) Cancel() { c.finish("cancelled") }
func (c *SemanticCompaction) Fail()   { c.finish("failed") }
func (c *SemanticCompaction) settleSlice(id, kind string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, v := range c.open {
		if v == id {
			c.open = append(c.open[:i], c.open[i+1:]...)
			break
		}
	}
	if c.record != nil {
		c.record(SemanticEdgeLedgerEvent{Type: kind, RequestID: id})
	}
}
func (c *SemanticCompaction) finish(status string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.finished {
		return
	}
	c.finished = true
	for _, id := range c.open {
		if c.record != nil {
			c.record(SemanticEdgeLedgerEvent{Type: "request_finished", RequestID: id})
		}
	}
	c.open = nil
	if c.record != nil {
		c.record(SemanticEdgeLedgerEvent{Type: "compaction_finished", CompactionID: c.ID, Status: CompactionStatus(status)})
	}
}
