package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

type boundaryEventSink func(map[string]any)
type TurnBoundary struct {
	recovery            overflowRecovery
	refinementReports   []chan struct{}
	refineCommandFailed atomic.Bool
	entryBaseline       *int
	jsonMode            bool
	sink                boundaryEventSink
	sinkMu              sync.Mutex
}

func newTurnBoundary(jsonMode bool) *TurnBoundary {
	return newTurnBoundaryWithSink(jsonMode, func(event map[string]any) {
		data, err := json.Marshal(event)
		if err == nil {
			fmt.Println(string(data))
		}
	})
}
func newTurnBoundaryWithSink(jsonMode bool, sink boundaryEventSink) *TurnBoundary {
	return &TurnBoundary{jsonMode: jsonMode, sink: sink}
}
func (b *TurnBoundary) runPreTurn(ctx context.Context, engine *core.SessionEngine, model types.Model, apiKey *string) error {
	if last := engine.Session.LastAssistantMessage(); last != nil && last.Standard != nil && last.Standard.Assistant != nil && last.Standard.Assistant.StopReason == agent.StopReasonAborted {
		engine.TurnBoundary.ClearPending()
	}
	outcome, err := b.overflowRecoveryAttempt(ctx, engine, model, apiKey, overflowPreTurn)
	if err != nil {
		return err
	}
	if b.entryBaseline == nil {
		n := len(engine.Session.Entries())
		b.entryBaseline = &n
	}
	if outcome == overflowNotApplicable {
		if err := b.requestedAndThresholdArms(ctx, engine, model, apiKey); err != nil {
			return err
		}
	}
	b.reset()
	return nil
}
func (b *TurnBoundary) runAtSettledTurn(ctx context.Context, engine *core.SessionEngine, model types.Model, apiKey *string) error {
	b.countSettledTurns(engine)
	b.consumeCompactAutoRefine(ctx, engine, model, apiKey, refineCheckpoint)
	finished := false
	for {
		outcome, err := b.overflowRecoveryAttempt(ctx, engine, model, apiKey, overflowSettledTurn)
		if err != nil {
			return err
		}
		if outcome == overflowRetryTurn {
			b.consumeCompactAutoRefine(ctx, engine, model, apiKey, refineCheckpoint)
			continue
		}
		finished = outcome == overflowFinished
		break
	}
	if !finished {
		if err := b.requestedAndThresholdArms(ctx, engine, model, apiKey); err != nil {
			return err
		}
	}
	return nil
}
func (b *TurnBoundary) admitContinuation(ctx context.Context, engine *core.SessionEngine, model types.Model, apiKey *string, prompt string) error {
	if err := b.runPreTurn(ctx, engine, model, apiKey); err != nil {
		return err
	}
	behavior := core.StreamingFollowUp
	_, err := engine.Prompt(ctx, prompt, core.PromptOptions{StreamingBehavior: &behavior, QueueIfBusy: true})
	if err != nil {
		return err
	}
	if err := engine.Session.Agent.WaitForIdle(ctx); err != nil {
		return err
	}
	return b.runAtSettledTurn(ctx, engine, model, apiKey)
}
func (b *TurnBoundary) dispose(ctx context.Context, engine *core.SessionEngine, model types.Model, apiKey *string) {
	b.waitForRefinementReports()
	b.consumeCompactAutoRefine(ctx, engine, model, apiKey, refineDispose)
	b.waitForRefinementReports()
}
func (b *TurnBoundary) emitJSON(event map[string]any) {
	if !b.jsonMode || b.sink == nil {
		return
	}
	b.sinkMu.Lock()
	defer b.sinkMu.Unlock()
	b.sink(event)
}
