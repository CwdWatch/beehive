package ai

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/types"
	"sort"
)

type fallbackModel struct {
	provider, id, name, api, baseURL     string
	reasoning                            bool
	input, output, cacheRead, cacheWrite float64
	contextWindow, maxTokens             uint64
	inputs                               []types.ModelInput
	thinking                             map[types.ModelThinkingLevel]*string
	headers                              map[string]string
	featured                             *bool
	compat                               map[string]json.RawMessage
}

var fallbackModels = []fallbackModel{
	{"anthropic", "claude-fable-5", "Claude Fable 5", "anthropic-messages", "https://api.anthropic.com", true, 10.0, 50.0, 1.0, 12.5, 1000000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil, types.ThinkingLevelXhigh: ptrString("xhigh"), types.ThinkingLevelMax: ptrString("max")}, nil, nil, nil},
	{"deepseek", "deepseek-v4-flash", "DeepSeek V4 Flash", "openai-completions", "https://api.deepseek.com", true, 0.14, 0.28, 0.0028, 0.0, 1000000, 384000, []types.ModelInput{types.ModelInputText}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelMinimal: nil, types.ThinkingLevelLow: nil, types.ThinkingLevelMedium: nil, types.ThinkingLevelHigh: ptrString("high"), types.ThinkingLevelXhigh: ptrString("max"), types.ThinkingLevelMax: nil}, nil, nil, map[string]json.RawMessage{"requiresReasoningContentOnAssistantMessages": json.RawMessage("true"), "thinkingFormat": json.RawMessage("\"deepseek\"")}},
	{"openai", "gpt-4", "GPT-4", "openai-responses", "https://api.openai.com/v1", false, 30.0, 60.0, 0.0, 0.0, 8192, 8192, []types.ModelInput{types.ModelInputText}, nil, nil, nil, nil},
	{"openai", "gpt-6.1-terra", "GPT-6.1 Terra", "openai-responses", "https://api.openai.com/v1", true, 1.0, 5.0, 0.05, 1.25, 272000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil, types.ThinkingLevelMinimal: nil, types.ThinkingLevelMax: ptrString("max")}, nil, nil, nil},
	{"openai", "gpt-6.2-astra", "GPT-6.2 Astra", "openai-responses", "https://api.openai.com/v1", true, 8.0, 40.0, 0.4, 10.0, 272000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil, types.ThinkingLevelMinimal: nil, types.ThinkingLevelMax: ptrString("max")}, nil, nil, nil},
	{"openai", "gpt-6.2-sol", "GPT-6.2 Sol", "openai-responses", "https://api.openai.com/v1", true, 2.0, 10.0, 0.1, 2.5, 272000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil, types.ThinkingLevelMinimal: nil, types.ThinkingLevelMax: ptrString("max")}, nil, nil, nil},
	{"openai-codex", "gpt-5.1", "GPT-5.1", "openai-codex-responses", "https://chatgpt.com/backend-api", true, 1.25, 10.0, 0.125, 0.0, 272000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, nil, nil, nil, nil},
	{"openrouter", "~anthropic/claude-fable-latest", "Anthropic: Claude Fable Latest", "openai-completions", "https://openrouter.ai/api/v1", true, 10.0, 50.0, 0.25, 12.5, 1000000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil, types.ThinkingLevelMinimal: nil, types.ThinkingLevelLow: ptrString("low"), types.ThinkingLevelMedium: ptrString("medium"), types.ThinkingLevelHigh: ptrString("high"), types.ThinkingLevelXhigh: ptrString("xhigh"), types.ThinkingLevelMax: ptrString("max")}, nil, nil, nil},
	{"orcarouter", "anthropic/claude-sonnet-4.6", "Anthropic: Claude Sonnet 4.6", "openai-completions", "https://api.orcarouter.ai/v1", true, 3.0, 15.0, 0.3, 0.0, 1000000, 64000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelMinimal: nil, types.ThinkingLevelLow: ptrString("low"), types.ThinkingLevelMedium: ptrString("medium"), types.ThinkingLevelHigh: ptrString("high"), types.ThinkingLevelXhigh: nil, types.ThinkingLevelMax: ptrString("max")}, nil, nil, nil},
}

func ptrString(s string) *string { return &s }
func ptrBool(b bool) *bool       { return &b }

var generatedModelCatalog = makeModelCatalog()

func makeModelCatalog() map[string]map[string]*types.Model {
	out := map[string]map[string]*types.Model{}
	for _, r := range fallbackModels {
		m := &types.Model{ID: r.id, Name: r.name, Api: r.api, Provider: r.provider, BaseURL: r.baseURL, Reasoning: r.reasoning, Input: r.inputs, Cost: types.ModelCost{Input: types.JsNumber(r.input), Output: types.JsNumber(r.output), CacheRead: types.JsNumber(r.cacheRead), CacheWrite: types.JsNumber(r.cacheWrite)}, ContextWindow: r.contextWindow, MaxTokens: r.maxTokens, ThinkingLevelMap: r.thinking, Headers: r.headers, Featured: r.featured}
		if len(r.compat) > 0 {
			o := types.NewOrderedObject()
			for k, v := range r.compat {
				o.Set(k, v)
			}
			m.Compat = &types.ModelCompat{Raw: o}
		}
		if out[r.provider] == nil {
			out[r.provider] = map[string]*types.Model{}
		}
		out[r.provider][r.id] = m
	}
	return out
}
func GetModel(provider, modelID string) *types.Model { return generatedModelCatalog[provider][modelID] }
func GetModels(provider string) []*types.Model {
	m := generatedModelCatalog[provider]
	out := make([]*types.Model, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
func GetProviders() []string {
	out := make([]string, 0, len(generatedModelCatalog))
	for p := range generatedModelCatalog {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}
