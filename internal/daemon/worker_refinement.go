package daemon

import (
	"context"
	"encoding/json"
	"sync"
)

type RefinementCommit struct {
	Rows   []json.RawMessage
	Result json.RawMessage
}
type RefinementResult struct {
	Commit *RefinementCommit
	Err    error
}
type RefinementPending <-chan RefinementResult

type RefinementOrigin struct {
	SessionID  string
	Generation string
}
type RefinementCore struct {
	mu     sync.Mutex
	Origin *RefinementOrigin
}
type RefinementEmitter interface {
	EmitRefinementRow(context.Context, string, string, json.RawMessage)
	EmitRefinementEvent(context.Context, string, string, json.RawMessage)
}

// CompletionSink waits for scheduled refinement work and emits only if its source session still exists.
func CompletionSink(ctx context.Context, core *RefinementCore, emitter RefinementEmitter, pending RefinementPending) {
	core.mu.Lock()
	var origin *RefinementOrigin
	if core.Origin != nil {
		copy := *core.Origin
		origin = &copy
	}
	core.mu.Unlock()
	if origin == nil {
		return
	}
	go func() {
		select {
		case <-ctx.Done():
			return
		case result, ok := <-pending:
			if !ok {
				result.Err = context.Canceled
			}
			core.mu.Lock()
			current := core.Origin
			valid := current != nil && current.SessionID == origin.SessionID && current.Generation == origin.Generation
			core.mu.Unlock()
			if !valid {
				return
			}
			if result.Err != nil {
				event, _ := json.Marshal(map[string]string{"type": "refine_failed", "error": result.Err.Error()})
				emitter.EmitRefinementEvent(ctx, origin.SessionID, origin.Generation, event)
				return
			}
			if result.Commit == nil {
				return
			}
			for _, row := range result.Commit.Rows {
				emitter.EmitRefinementRow(ctx, origin.SessionID, origin.Generation, row)
			}
			var event any
			if json.Unmarshal(result.Commit.Result, &event) != nil {
				event = json.RawMessage(result.Commit.Result)
			}
			payload, _ := json.Marshal(map[string]any{"type": "refine_complete", "result": event})
			emitter.EmitRefinementEvent(ctx, origin.SessionID, origin.Generation, payload)
		}
	}()
}
