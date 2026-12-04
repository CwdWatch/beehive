package core

import "github.com/csmoke66/beehive/internal/types"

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
	context := parent.TotalTokens
	if context == 0 {
		context = parent.Input + parent.Output + parent.CacheRead + parent.CacheWrite
	}
	AddAssistantUsage(parent, child)
	parent.TotalTokens = context
}
