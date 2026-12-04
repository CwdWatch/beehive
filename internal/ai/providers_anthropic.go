package ai

import (
	"encoding/json"
	"fmt"
	shared "github.com/csmoke66/beehive/internal/types"
	"os"
	"sort"
	"strings"
)

const (
	APIAnthropicMessages         = "anthropic-messages"
	anthropicVersion             = "2023-06-01"
	oauthBeta                    = "oauth-2025-04-20"
	claudeCodeVersion            = "2.1.332"
	fineGrainedToolStreamingBeta = "fine-grained-tool-streaming-2025-05-14"
	interleavedThinkingBeta      = "interleaved-thinking-2025-05-14"
	compactionBeta               = "compact-2026-09-04"
)

var claudeCodeTools = [...]string{"Read", "Write", "Edit", "Bash", "Grep", "Glob", "AskUserQuestion", "EnterPlanMode", "ExitPlanMode", "KillShell", "NotebookEdit", "Skill", "Task", "TaskOutput", "TodoWrite", "WebFetch", "WebSearch"}

func toClaudeCodeName(name string) string {
	for _, tool := range claudeCodeTools {
		if strings.EqualFold(tool, name) {
			return tool
		}
	}
	return name
}
func fromClaudeCodeName(name string, tools []Tool) string {
	for _, tool := range tools {
		if strings.EqualFold(tool.Name, name) {
			return tool.Name
		}
	}
	return name
}

type AnthropicEffort uint8

const (
	AnthropicEffortLow AnthropicEffort = iota
	AnthropicEffortMedium
	AnthropicEffortHigh
	AnthropicEffortXhigh
	AnthropicEffortMax
)

func (e AnthropicEffort) String() string {
	switch e {
	case AnthropicEffortLow:
		return "low"
	case AnthropicEffortMedium:
		return "medium"
	case AnthropicEffortHigh:
		return "high"
	case AnthropicEffortXhigh:
		return "xhigh"
	case AnthropicEffortMax:
		return "max"
	}
	return ""
}

type AnthropicThinkingDisplay uint8

const (
	AnthropicThinkingSummarized AnthropicThinkingDisplay = iota
	AnthropicThinkingOmitted
)

func (d AnthropicThinkingDisplay) String() string {
	if d == AnthropicThinkingSummarized {
		return "summarized"
	}
	return "omitted"
}

type AnthropicToolChoice struct {
	Kind string
	Name string
}

func (c AnthropicToolChoice) MarshalJSON() ([]byte, error) {
	switch c.Kind {
	case "auto", "any", "none":
		return json.Marshal(struct {
			Type string `json:"type"`
		}{c.Kind})
	case "tool":
		return json.Marshal(struct {
			Type string `json:"type"`
			Name string `json:"name"`
		}{"tool", c.Name})
	default:
		return nil, fmt.Errorf("unknown Anthropic tool choice %q", c.Kind)
	}
}

type AnthropicOptions struct {
	Base                 StreamOptions
	ThinkingEnabled      *bool
	ThinkingBudgetTokens *uint64
	Effort               *AnthropicEffort
	ThinkingDisplay      *AnthropicThinkingDisplay
	InterleavedThinking  *bool
	ToolChoice           *AnthropicToolChoice
}

func AnthropicOptionsFromBase(base StreamOptions) AnthropicOptions {
	return AnthropicOptions{Base: base}
}

type ResolvedAnthropicCompat struct {
	SupportsEagerToolInputStreaming bool
	SupportsLongCacheRetention      bool
	RequiresThinkingSignature       bool
}

func getAnthropicCompat(model *Model) ResolvedAnthropicCompat {
	compat := AnthropicMessagesCompat{}
	has := false
	if model.Compat != nil {
		if kind, err := model.Compat.Kind(); err == nil && kind.AnthropicMessages != nil {
			compat = *kind.AnthropicMessages
			has = true
		}
	}
	eager, long, sig := true, true, isClaudeModel(model)
	if has {
		if compat.SupportsEagerToolInputStreaming != nil {
			eager = *compat.SupportsEagerToolInputStreaming
		}
		if compat.SupportsLongCacheRetention != nil {
			long = *compat.SupportsLongCacheRetention
		}
		if compat.RequiresThinkingSignature != nil {
			sig = *compat.RequiresThinkingSignature
		}
	}
	return ResolvedAnthropicCompat{eager, long, sig}
}
func isClaudeModel(model *Model) bool {
	return model.Provider == "anthropic" || strings.Contains(strings.ToLower(model.ID), "claude")
}

type CacheControl struct{ TTL *string }

func (c CacheControl) MarshalJSON() ([]byte, error) {
	v := map[string]string{"type": "ephemeral"}
	if c.TTL != nil {
		v["ttl"] = *c.TTL
	}
	return json.Marshal(v)
}
func (c CacheControl) Duration() string {
	if c.TTL != nil && *c.TTL == "1h" {
		return "1h"
	}
	return "5m"
}

func resolveCacheRetention(retention *CacheRetention) CacheRetention {
	if retention != nil {
		return *retention
	}
	if os.Getenv("BEEHIVE_CACHE_RETENTION") == "long" {
		return anthropicCacheRetentionLong
	}
	return anthropicCacheRetentionShort
}
func getCacheControl(model *Model, retention *CacheRetention) (CacheRetention, *CacheControl) {
	resolved := resolveCacheRetention(retention)
	if resolved == anthropicCacheRetentionNone {
		return resolved, nil
	}
	var ttl *string
	if resolved == anthropicCacheRetentionLong && getAnthropicCompat(model).SupportsLongCacheRetention {
		v := "1h"
		ttl = &v
	}
	return resolved, &CacheControl{TTL: ttl}
}

func isAlwaysOnAdaptiveThinkingModel(modelID string) bool {
	return strings.Contains(modelID, "fable-5") || strings.Contains(modelID, "mythos-5") || strings.Contains(modelID, "mythos-preview") || strings.Contains(modelID, "opus-5-5") || strings.Contains(modelID, "opus-5.5")
}
func thinkingOffIsBetweenTools(modelID string) bool {
	return strings.Contains(modelID, "sonnet-5-5") || strings.Contains(modelID, "sonnet-5.5")
}
func supportsAdaptiveThinking(modelID string) bool {
	for _, needle := range []string{"opus-4-6", "opus-4.6", "opus-5", "opus-4-7", "opus-4.7", "opus-4-8", "opus-4.8", "sonnet-4-6", "sonnet-4.6", "sonnet-5", "haiku-5", "fable-5", "mythos-5", "mythos-preview"} {
		if strings.Contains(modelID, needle) {
			return true
		}
	}
	return false
}
func mapThinkingLevelToEffort(model *Model, level *ModelThinkingLevel) AnthropicEffort {
	var effective *ModelThinkingLevel
	if level != nil {
		v := ClampThinkingLevel(model, *level)
		effective = &v
	}
	if effective != nil {
		if mapped, ok := model.ThinkingLevelMap[*effective]; ok && mapped != nil {
			switch *mapped {
			case "low":
				return AnthropicEffortLow
			case "medium":
				return AnthropicEffortMedium
			case "xhigh":
				return AnthropicEffortXhigh
			case "max":
				return AnthropicEffortMax
			default:
				return AnthropicEffortHigh
			}
		}
	}
	if effective == nil {
		return AnthropicEffortHigh
	}
	switch *effective {
	case shared.ThinkingLevelMinimal, shared.ThinkingLevelLow:
		return AnthropicEffortLow
	case shared.ThinkingLevelMedium:
		return AnthropicEffortMedium
	case shared.ThinkingLevelXhigh:
		return AnthropicEffortXhigh
	case shared.ThinkingLevelMax:
		return AnthropicEffortMax
	default:
		return AnthropicEffortHigh
	}
}
func isOAuthToken(apiKey string) bool { return strings.Contains(apiKey, "sk-ant-oat") }
func shouldUseFineGrainedToolStreamingBeta(model *Model, context *Context) bool {
	return len(context.Tools) > 0 && !getAnthropicCompat(model).SupportsEagerToolInputStreaming
}

func mergeHeaders(sources ...map[string]any) map[string]any {
	merged := make(map[string]any)
	for _, source := range sources {
		for k, v := range source {
			merged[k] = v
		}
	}
	return merged
}
func headersToPairs(headers map[string]any) [][2]string {
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([][2]string, 0, len(keys))
	for _, key := range keys {
		if value, ok := headers[key].(string); ok {
			out = append(out, [2]string{key, value})
		}
	}
	return out
}
func stringHeaders(headers map[string]string) map[string]any {
	if headers == nil {
		return nil
	}
	out := make(map[string]any, len(headers))
	for k, v := range headers {
		out[k] = v
	}
	return out
}
func buildRequestHeaders(model *Model, apiKey string, interleavedThinking, useFineGrainedToolStreaming, needsCompactionBeta bool, optionsHeaders map[string]string, sessionID *string) ([][2]string, bool) {
	oauth := isOAuthToken(apiKey)
	needsInterleaved := interleavedThinking && !supportsAdaptiveThinking(model.ID)
	betas := make([]string, 0, 3)
	if needsCompactionBeta {
		betas = append(betas, compactionBeta)
	}
	if useFineGrainedToolStreaming {
		betas = append(betas, fineGrainedToolStreamingBeta)
	}
	if needsInterleaved {
		betas = append(betas, interleavedThinkingBeta)
	}
	var beta *string
	if len(betas) > 0 {
		v := strings.Join(betas, ",")
		beta = &v
	}
	modelHeaders := stringHeaders(model.Headers)
	optionHeaders := stringHeaders(optionsHeaders)
	var defaults map[string]any
	switch model.Provider {
	case "cloudflare-ai-gateway":
		h := map[string]any{"accept": "application/json", "anthropic-dangerous-direct-browser-access": "true", "cf-aig-authorization": "Bearer " + apiKey, "x-api-key": nil, "Authorization": nil}
		if beta != nil {
			h["anthropic-beta"] = *beta
		}
		defaults = mergeHeaders(h, modelHeaders, optionHeaders)
	case "github-copilot":
		h := map[string]any{"accept": "application/json", "anthropic-dangerous-direct-browser-access": "true"}
		if beta != nil {
			h["anthropic-beta"] = *beta
		}
		defaults = mergeHeaders(h, modelHeaders, optionHeaders)
	default:
		h := map[string]any{"accept": "application/json", "anthropic-dangerous-direct-browser-access": "true"}
		if oauth {
			all := []string{"claude-code-20250219", oauthBeta}
			all = append(all, betas...)
			h["anthropic-beta"] = strings.Join(all, ",")
			h["user-agent"] = "claude-cli/" + claudeCodeVersion
			h["x-app"] = "cli"
		} else if beta != nil {
			h["anthropic-beta"] = *beta
		}
		defaults = mergeHeaders(h, modelHeaders, optionHeaders)
	}
	pairs := headersToPairs(defaults)
	ApplyOpenCodeHeaders(&pairs, model.Provider, sessionID)
	pairs = append([][2]string{{"anthropic-version", anthropicVersion}}, pairs...)
	if model.Provider == "cloudflare-ai-gateway" || model.Provider == "github-copilot" || oauth {
		pairs = append(pairs, [2]string{"Authorization", "Bearer " + apiKey})
	} else {
		pairs = append(pairs, [2]string{"x-api-key", apiKey})
	}
	return pairs, oauth
}

func streamSimpleAnthropic(model Model, input Context, options *SimpleStreamOptions) *AssistantMessageEventStream {
	var key *string
	if options != nil {
		key = options.Base.APIKey
	}
	if key == nil {
		if v := GetEnvAPIKey(model.Provider); v != "" {
			key = &v
		}
	}
	if key == nil {
		return MissingAPIKeyEventStream(model.Api, &model)
	}
	base := buildBaseOptions(model, options, key)
	var reasoning *ModelThinkingLevel
	if options != nil {
		reasoning = options.Reasoning
	}
	if reasoning == nil || *reasoning == shared.ThinkingLevelOff {
		enabled := false
		o := AnthropicOptionsFromBase(base)
		o.ThinkingEnabled = &enabled
		return streamAnthropic(model, input, &o)
	}
	if supportsAdaptiveThinking(model.ID) {
		effort := mapThinkingLevelToEffort(&model, reasoning)
		enabled := true
		o := AnthropicOptionsFromBase(base)
		o.ThinkingEnabled = &enabled
		o.Effort = &effort
		return streamAnthropic(model, input, &o)
	}
	var budgets *ThinkingBudgets
	if options != nil {
		budgets = options.ThinkingBudgets
	}
	adjusted, thinkingBudget, err := adjustMaxTokensForThinking(base.MaxTokens, model.MaxTokens, *reasoning, budgets)
	if err != nil {
		return FailedAssistantMessageEventStream(model.Api, &model, err.Error())
	}
	base.MaxTokens = &adjusted
	enabled := true
	o := AnthropicOptionsFromBase(base)
	o.ThinkingEnabled = &enabled
	o.ThinkingBudgetTokens = &thinkingBudget
	return streamAnthropic(model, input, &o)
}

type AnthropicMessagesProvider struct{}

func (AnthropicMessagesProvider) API() string { return APIAnthropicMessages }
func (AnthropicMessagesProvider) Stream(model Model, input Context, options *StreamOptions) *AssistantMessageEventStream {
	var o *AnthropicOptions
	if options != nil {
		v := AnthropicOptionsFromBase(*options)
		o = &v
	}
	return streamAnthropic(model, input, o)
}
func (AnthropicMessagesProvider) StreamSimple(model Model, input Context, options *SimpleStreamOptions) *AssistantMessageEventStream {
	return streamSimpleAnthropic(model, input, options)
}

// TODO(go-port): replace this temporary error stream with the Anthropic SSE implementation.
func streamAnthropic(model Model, input Context, options *AnthropicOptions) *AssistantMessageEventStream {
	return FailedAssistantMessageEventStream(model.Api, &model, "Anthropic streaming is not ported")
}
