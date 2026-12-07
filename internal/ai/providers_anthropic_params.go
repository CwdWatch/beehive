package ai

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/types"
)

// buildParams assembles the Anthropic Messages request body.
func buildParams(model Model, context Context, isOAuth bool, options *AnthropicOptions, cacheControl *CacheControl) map[string]any {
	var base StreamOptions
	if options != nil {
		base = options.Base
	}
	params := map[string]any{"model": model.ID, "messages": ConvertMessages(&context, &model, isOAuth, cacheControl), "max_tokens": model.MaxTokens / 3, "stream": true}
	if base.MaxTokens != nil {
		params["max_tokens"] = *base.MaxTokens
	}
	if isOAuth {
		system := []any{map[string]any{"type": "text", "text": "You are Claude Code, Anthropic's official CLI for Claude."}}
		if cacheControl != nil {
			system[0].(map[string]any)["cache_control"] = cacheControl
		}
		if context.SystemPrompt != nil {
			entry := map[string]any{"type": "text", "text": SanitizeSurrogates(*context.SystemPrompt)}
			if cacheControl != nil {
				entry["cache_control"] = cacheControl
			}
			system = append(system, entry)
		}
		params["system"] = system
	} else if context.SystemPrompt != nil {
		entry := map[string]any{"type": "text", "text": SanitizeSurrogates(*context.SystemPrompt)}
		if cacheControl != nil {
			entry["cache_control"] = cacheControl
		}
		params["system"] = []any{entry}
	}
	if base.Temperature != nil {
		thinkingEnabled := options != nil && options.ThinkingEnabled != nil && *options.ThinkingEnabled
		if !thinkingEnabled && !isAlwaysOnAdaptiveThinkingModel(model.ID) {
			params["temperature"] = *base.Temperature
		}
	}
	if len(context.Tools) > 0 {
		params["tools"] = ConvertTools(context.Tools, isOAuth, getAnthropicCompat(&model).SupportsEagerToolInputStreaming, cacheControl)
	}
	if model.Reasoning {
		enabled := options != nil && options.ThinkingEnabled != nil && *options.ThinkingEnabled
		disabled := options != nil && options.ThinkingEnabled != nil && !*options.ThinkingEnabled
		if enabled {
			display := AnthropicThinkingSummarized
			if options.ThinkingDisplay != nil {
				display = *options.ThinkingDisplay
			}
			if supportsAdaptiveThinking(model.ID) {
				params["thinking"] = map[string]any{"type": "adaptive", "display": display.String()}
				if options.Effort != nil {
					params["output_config"] = map[string]any{"effort": options.Effort.String()}
				}
			} else {
				budget := uint64(1024)
				if options.ThinkingBudgetTokens != nil {
					budget = *options.ThinkingBudgetTokens
				}
				params["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget, "display": display.String()}
			}
		} else if disabled && !isAlwaysOnAdaptiveThinkingModel(model.ID) {
			off := "disabled"
			if thinkingOffIsBetweenTools(model.ID) {
				off = "between_tools"
			}
			params["thinking"] = map[string]any{"type": off}
		}
	}
	if raw, ok := base.Metadata["user_id"]; ok {
		var userID *string
		if json.Unmarshal(raw, &userID) == nil && userID != nil {
			params["metadata"] = map[string]any{"user_id": *userID}
		}
	}
	if options != nil && options.ToolChoice != nil {
		params["tool_choice"] = options.ToolChoice
	}
	return params
}

func anthropicModelForParams(id string) Model {
	return Model{ID: id, Name: id, Api: APIAnthropicMessages, Provider: "anthropic", Reasoning: true, Input: []types.ModelInput{types.ModelInputText}, ContextWindow: 200000, MaxTokens: 64000}
}
