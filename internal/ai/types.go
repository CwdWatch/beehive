package ai

import (
	"context"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/types"
)

type StreamOptions struct {
	Temperature    *float64
	MaxTokens      *uint64
	Signal         context.Context
	APIKey         *string
	Transport      *types.Transport
	ServiceTier    *types.ServiceTier
	CacheRetention *types.CacheRetention
	SessionID      *string
	TailContext    *string
	OnPayload      func(json.RawMessage, *types.Model) json.RawMessage
	OnResponse     func(types.ProviderResponse, *types.Model)
	Headers        map[string]string
	TimeoutMS      *uint64
	Metadata       map[string]json.RawMessage
}
type SimpleStreamOptions struct {
	Base            StreamOptions
	Reasoning       *types.ModelThinkingLevel
	ThinkingBudgets *types.ThinkingBudgets
}

func SimpleStreamOptionsFromBase(base StreamOptions) SimpleStreamOptions {
	return SimpleStreamOptions{Base: base}
}
func (m *types.Model) SupportsImageInput() bool {
	for _, v := range m.Input {
		if v == types.ModelInputImage {
			return true
		}
	}
	return false
}
func (m *types.Model) SupportsVideoInput() bool {
	for _, v := range m.Input {
		if v == types.ModelInputVideo {
			return true
		}
	}
	return false
}
func (m *types.Model) ThinkingLevelMapValue(level types.ModelThinkingLevel) (*string, bool) {
	v, ok := m.ThinkingLevelMap[level]
	return v, ok
}
func DoneReason(reason types.StopReason) types.DoneStopReason {
	switch reason {
	case types.StopReasonStop:
		return "stop"
	case types.StopReasonLength:
		return "length"
	case types.StopReasonToolUse:
		return "toolUse"
	default:
		return ""
	}
}
func ErrorReason(reason types.StopReason) types.ErrorStopReason {
	if reason == types.StopReasonAborted {
		return "aborted"
	}
	return "error"
}
func UsageTotalTokens(u *types.Usage) uint64 { return u.Input + u.Output + u.CacheRead + u.CacheWrite }
func ZeroModelCost() types.ModelCost         { return types.ModelCost{} }
