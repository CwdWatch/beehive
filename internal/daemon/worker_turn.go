package daemon

import (
	"context"
	"sync"
)

type TurnExecution func(context.Context, Lane, []QueuedItem) TurnSettle

// TurnRunner executes admitted queue batches serially and settles every item's waiter.
type TurnRunner struct {
	Core    *SessionCore
	Mu      *sync.Mutex
	Work    <-chan struct{}
	Paused  func() bool
	Execute TurnExecution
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
			if core == nil || core.HoldsBackgroundWakes() || (r.Paused != nil && r.Paused()) {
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
			r.Mu.Unlock()
			settle := r.Execute(ctx, lane, batch)
			r.Mu.Lock()
			core.Busy = false
			r.Mu.Unlock()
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
