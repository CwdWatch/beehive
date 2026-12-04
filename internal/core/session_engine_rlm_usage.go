package core

import (
	"context"
	"github.com/csmoke66/beehive/internal/types"
)

// AddAssistantUsage combines every token and cost counter with saturating integer sums.
func AddAssistantUsage(total *types.Usage, usage types.Usage) {
	total.Input = saturatingAdd(total.Input, usage.Input)
	total.Output = saturatingAdd(total.Output, usage.Output)
	total.CacheRead = saturatingAdd(total.CacheRead, usage.CacheRead)
	total.CacheWrite = saturatingAdd(total.CacheWrite, usage.CacheWrite)
	total.TotalTokens = saturatingAdd(total.TotalTokens, usage.TotalTokens)
	total.Cost.Input += usage.Cost.Input
	total.Cost.Output += usage.Cost.Output
	total.Cost.CacheRead += usage.Cost.CacheRead
	total.Cost.CacheWrite += usage.Cost.CacheWrite
	total.Cost.Total += usage.Cost.Total
}
func saturatingAdd(a, b uint64) uint64 {
	if ^uint64(0)-a < b {
		return ^uint64(0)
	}
	return a + b
}

// AttributeChildUsage folds child spend while preserving the parent's context-token total.
func AttributeChildUsage(parent *types.Usage, child types.Usage) {
	contextTokens := parent.TotalTokens
	if contextTokens == 0 {
		contextTokens = parent.Input + parent.Output + parent.CacheRead + parent.CacheWrite
	}
	AddAssistantUsage(parent, child)
	parent.TotalTokens = contextTokens
}

// ChildUsageAppendResult is the authoritative aggregate returned by the durable store.
type ChildUsageAppendResult struct {
	Usage    types.Usage
	Existing bool
}

// BilledRowSink observes one durable billed row.
type BilledRowSink func(types.Usage)

// RlmChildUsageStore is the durable transcript boundary for RLM usage attribution.
type RlmChildUsageStore interface {
	LastAssistant(ctx context.Context) (rowID string, usage types.Usage, found bool, err error)
	AppendAttribution(ctx context.Context, rowID, targetID string, childUsage types.Usage, origin *types.ChildUsageOrigin) (ChildUsageAppendResult, error)
	AppendModelUsage(ctx context.Context, sessionID string, usage ModelUsage) error
	ObserveBilledRows(ctx context.Context, sink BilledRowSink) error
}
