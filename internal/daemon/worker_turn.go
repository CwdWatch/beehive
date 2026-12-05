package daemon

import (
	"context"
	"encoding/json"
	"sync"
)

type TurnExecution func(context.Context, Lane, []QueuedItem) TurnSettle

// promptRequest converts one admitted queue batch into the engine wire request.
// The first item anchors the request; later items remain co-delivered rows.
func promptRequest(first QueuedItem, batched []QueuedItem, lane Lane) PromptRequest {
	rows := make([]PromptBatchRow, 0, len(batched))
	for _, item := range batched {
		images := make([]json.RawMessage, 0, len(item.Images))
		for _, image := range item.Images {
			if encoded, err := json.Marshal(image); err == nil {
				images = append(images, encoded)
			}
		}
		rows = append(rows, PromptBatchRow{Text: item.Message, Images: images})
	}
	images := make([]json.RawMessage, 0, len(first.Images))
	for _, image := range first.Images {
		if encoded, err := json.Marshal(image); err == nil {
			images = append(images, encoded)
		}
	}
	behavior := "steer"
	if lane == LaneFollowUp {
		behavior = "follow_up"
	}
	return PromptRequest{Message: first.Message, Source: "user", Images: images, CustomMessage: first.CustomMessage, Batch: rows, StreamingBehavior: &behavior}
}

// TurnRunner executes admitted queue batches serially and settles every item's waiter.
type TurnRunner struct {
	Core    *SessionCore
	Mu      *sync.Mutex
	Work    <-chan struct{}
	Paused  func() bool
	Execute TurnExecution
	// BeforeExecute and AfterExecute expose the same admission/settle boundaries
	// used by the worker to publish action state and roster updates.
	BeforeExecute func(Lane, []QueuedItem)
	AfterExecute  func(Lane, []QueuedItem, TurnSettle)
}

func (r *TurnRunner) Run(ctx context.Context) {
	if r.Mu == nil {
		r.Mu = &sync.Mutex{}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-r.Work:
			if !ok {
				return
			}
		}
		for {
			r.Mu.Lock()
			core := r.Core
			if core == nil || core.ShutdownRequested || core.QueuedInputSuspended || core.HoldsBackgroundWakes() || (r.Paused != nil && r.Paused()) {
				r.Mu.Unlock()
				break
			}
			lane := LaneSteering
			if len(core.Steering) == 0 {
				lane = LaneFollowUp
			}
			batch := gatherDeliveryBatch(core, lane)
			if len(batch) == 0 {
				core.Busy = false
				r.Mu.Unlock()
				break
			}
			core.Busy = true
			core.AbortRequested = false
			core.TurnCancelled = false
			r.Mu.Unlock()
			if r.BeforeExecute != nil {
				r.BeforeExecute(lane, batch)
			}
			settle := TurnSettle{Kind: TurnFailed, Text: "turn executor is unavailable"}
			if r.Execute != nil {
				settle = r.Execute(ctx, lane, batch)
			}
			r.Mu.Lock()
			core.Busy = false
			r.Mu.Unlock()
			if r.AfterExecute != nil {
				r.AfterExecute(lane, batch, settle)
			}
			for _, item := range batch {
				if item.Done != nil {
					item.Done <- settle
					close(item.Done)
				}
			}
			if settle.Kind == TurnAborted || settle.Kind == TurnFailed {
				break
			}
		}
	}
}
