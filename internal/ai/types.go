package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
)

const (
	ThinkingLevelOff                            = types.ThinkingLevelOff
	ThinkingLevelMinimal                        = types.ThinkingLevelMinimal
	ThinkingLevelLow                            = types.ThinkingLevelLow
	ThinkingLevelMedium                         = types.ThinkingLevelMedium
	ThinkingLevelHigh                           = types.ThinkingLevelHigh
	ThinkingLevelXhigh                          = types.ThinkingLevelXhigh
	ThinkingLevelMax                            = types.ThinkingLevelMax
	CacheRetentionNone           CacheRetention = "none"
	CacheRetentionShort          CacheRetention = "short"
	CacheRetentionLong           CacheRetention = "long"
	anthropicCacheRetentionNone  CacheRetention = "none"
	anthropicCacheRetentionShort CacheRetention = "short"
	anthropicCacheRetentionLong  CacheRetention = "long"
)

type OnPayloadHook func(json.RawMessage, *types.Model) *json.RawMessage
type OnResponseHook func(types.ProviderResponse, *types.Model)
type UserBlockPayload struct {
	Kind     string
	Text     string
	Data     string
	MimeType string
	Name     string
	Opaque   string
}

const RefusalDetailsKey = "refusalDetails"
const UnsupportedVideoPlaceholder = "(video omitted: this provider does not support video input)"

// StreamOptions controls a provider request, including request-local hooks and transport metadata.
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
	OnPayload      OnPayloadHook
	OnResponse     OnResponseHook
	Headers        map[string]string
	TimeoutMS      *uint64
	Metadata       map[string]json.RawMessage
}
type Api = types.Api
type KnownApi = types.KnownApi
type KnownProvider = types.KnownProvider
type ThinkingLevelMap = types.ThinkingLevelMap
type CacheRetention = types.CacheRetention
type Transport = types.Transport
type ProviderResponse = types.ProviderResponse
type VideoContent = types.VideoContent
type TextSignatureV1 = types.TextSignatureV1
type DoneStopReason = types.DoneStopReason
type ErrorStopReason = types.ErrorStopReason
type ToolResultMessage = types.ToolResultMessage
type DiagnosticCode = types.DiagnosticCode
type AssistantMessageDiagnostic = types.AssistantMessageDiagnostic
type DiagnosticErrorInfo = types.DiagnosticErrorInfo
type UserMessageContent = types.UserContent
type UserOrToolContent = types.UserContentBlock
type AnthropicMessagesCompat = types.AnthropicMessagesCompat
type OpenAiCompletionsCompat = types.OpenAiCompletionsCompat
type OpenAiResponsesCompat = types.OpenAiResponsesCompat
type MaxTokensField = types.MaxTokensField
type ThinkingFormat = types.ThinkingFormat
type CacheControlFormat = types.CacheControlFormat
type CompatKind = types.CompatKind
type OpenRouterSort = types.OpenRouterSort
type OpenRouterThreshold = types.OpenRouterThreshold
type OpenRouterMaxPrice = types.OpenRouterMaxPrice
type NumOrString = types.NumOrString

type SimpleStreamOptions struct {
	Base            StreamOptions
	Reasoning       *types.ModelThinkingLevel
	ThinkingBudgets *types.ThinkingBudgets
}

func SimpleStreamOptionsFromBase(base StreamOptions) SimpleStreamOptions {
	return SimpleStreamOptions{Base: base}
}
func SupportsImageInput(m *types.Model) bool {
	for _, v := range m.Input {
		if v == types.ModelInputImage {
			return true
		}
	}
	return false
}
func SupportsVideoInput(m *types.Model) bool {
	for _, v := range m.Input {
		if v == types.ModelInputVideo {
			return true
		}
	}
	return false
}
func SupportsAudioInput(m *types.Model) bool {
	for _, v := range m.Input {
		if v == types.ModelInputAudio {
			return true
		}
	}
	return false
}
func SupportsFileInput(m *types.Model) bool {
	for _, v := range m.Input {
		if v == types.ModelInputFile {
			return true
		}
	}
	return false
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
		panic(fmt.Sprintf("stop reason %q cannot terminate a done event", reason))
	}
}
func ErrorReason(reason types.StopReason) types.ErrorStopReason {
	if reason == types.StopReasonAborted {
		return "aborted"
	}
	return "error"
}
func UsageTotalTokens(u *types.Usage) uint64 { return u.Input + u.Output + u.CacheRead + u.CacheWrite }

func UserBlockPayloadFor(block types.UserContentBlock) UserBlockPayload {
	if block.Type == "text" {
		return UserBlockPayload{Kind: "text", Text: block.Text}
	}
	if block.Type != "image" && block.Type != "video" && block.Type != "audio" && block.Type != "file" {
		var fields map[string]json.RawMessage
		if json.Unmarshal(block.Raw, &fields) == nil {
			var text *string
			if json.Unmarshal(fields["text"], &text) == nil && text != nil {
				return UserBlockPayload{Kind: "text", Text: *text}
			}
		}
	}
	if data, mimeType, ok := block.ImageValue(); ok {
		return UserBlockPayload{Kind: "image", Data: data, MimeType: mimeType}
	}
	switch block.Type {
	case "video", "audio", "file":
		return UserBlockPayload{Kind: block.Type, Data: block.Data, MimeType: block.MimeType, Name: block.Name}
	}
	raw, err := json.Marshal(block)
	if err != nil {
		return UserBlockPayload{Kind: "opaque", Opaque: fmt.Sprintf("{\"serialize_error\": %q}", err.Error())}
	}
	return UserBlockPayload{Kind: "opaque", Opaque: opaqueUserContentText(raw)}
}
