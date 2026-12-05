package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

type refineSurface uint8

const (
	refineCheckpoint refineSurface = iota
	refineDispose
)

func (b *TurnBoundary) reportBackgroundRefinement(run func() (*core.RefinementResult, error), failsRun bool) {
	b.reportOptionalRefinement(run, true, failsRun)
}
func (b *TurnBoundary) reportOptionalRefinement(run func() (*core.RefinementResult, error), emit, failsRun bool) {
	active := b.refinementReports[:0]
	for _, report := range b.refinementReports {
		select {
		case <-report:
		default:
			active = append(active, report)
		}
	}
	b.refinementReports = active
	done := make(chan struct{})
	b.refinementReports = append(b.refinementReports, done)
	failed := &b.refineCommandFailed
	go func() {
		defer close(done)
		result, err := run()
		if failsRun && err != nil {
			failed.Store(true)
		}
		if !emit {
			return
		}
		if err != nil {
			if b.jsonMode {
				b.emitJSON(map[string]any{"type": "refine_failed", "error": err.Error()})
			} else {
				fmt.Fprintf(os.Stderr, "beehive: refinement failed: %s\n", err)
			}
			return
		}
		if b.jsonMode && result != nil {
			b.emitJSON(map[string]any{"type": "refine_complete", "result": result})
		}
	}()
}
func (b *TurnBoundary) refineCommandFailedValue() bool { return b.refineCommandFailed.Load() }
func (b *TurnBoundary) waitForRefinementReports() {
	for _, done := range b.refinementReports {
		<-done
	}
	b.refinementReports = nil
}
func (b *TurnBoundary) countSettledTurns(engine *core.SessionEngine) {
	if b.entryBaseline == nil {
		return
	}
	entries := engine.Session.Entries()
	if *b.entryBaseline > len(entries) {
		b.entryBaseline = intPointer(len(entries))
		return
	}
	for _, entry := range entries[*b.entryBaseline:] {
		if entry.Type != "message" {
			continue
		}
		raw := entry.Fields.Values["message"]
		var message agent.AgentMessage
		if json.Unmarshal(raw, &message) != nil || message.Assistant == nil {
			continue
		}
		reason := message.Assistant.StopReason
		if reason == agent.StopReasonError || reason == agent.StopReasonAborted {
			continue
		}
		engine.Session.NoteSettledTurnSinceAutoRefineReview()
	}
	b.entryBaseline = intPointer(len(entries))
}
func intPointer(v int) *int { return &v }
func (b *TurnBoundary) consumeCompactAutoRefine(ctx context.Context, engine *core.SessionEngine, model types.Model, apiKey *string, surface refineSurface) {
	if !engine.Session.CompactAutoRefinePending() {
		return
	}
	for _, job := range b.refinementReports {
		select {
		case <-job:
		default:
			return
		}
	}
	mode := core.CompactAutoRefineCheckpoint
	if surface == refineDispose {
		mode = core.CompactAutoRefineDispose
	}
	emit := surface == refineCheckpoint
	b.reportOptionalRefinement(func() (*core.RefinementResult, error) {
		known := make(map[string]struct{})
		for _, entry := range engine.Session.Entries() {
			known[entry.ID] = struct{}{}
		}
		result, err := engine.Session.ConsumeCompactAutoRefine(ctx, &model, apiKey, mode)
		if err == nil && emit {
			for _, entry := range engine.Session.Entries() {
				if _, existed := known[entry.ID]; existed || (entry.Type != "custom" && entry.Type != "custom_message") {
					continue
				}
				data, marshalErr := json.Marshal(entry.Fields)
				if marshalErr != nil {
					continue
				}
				var row types.CustomMessage
				if json.Unmarshal(data, &row) == nil {
					b.emitMessagePair(customRowWireValue(row))
				}
			}
		}
		return result, err
	}, emit, false)
}
func (b *TurnBoundary) startRefinementReport(ctx context.Context, engine *core.SessionEngine, model types.Model, apiKey *string, failsRun bool, run func(context.Context, *core.SessionEngine, types.Model, *string) (*core.RefinementResult, error)) {
	b.reportBackgroundRefinement(func() (*core.RefinementResult, error) { return run(ctx, engine, model, apiKey) }, failsRun)
}
