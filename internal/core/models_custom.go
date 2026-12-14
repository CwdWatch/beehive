package core

import (
	"encoding/json"
	"sort"
	"strings"
	"unicode"

	"github.com/csmoke66/beehive/internal/types"
)

// StripJSONComments removes line comments and commas immediately before a JSON closer, without changing quoted strings.
func StripJSONComments(input string) string {
	var b strings.Builder
	quoted, escaped := false, false
	rs := []rune(input)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		if quoted {
			b.WriteRune(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				quoted = false
			}
			continue
		}
		if c == '"' {
			quoted = true
			b.WriteRune(c)
			continue
		}
		if c == '/' && i+1 < len(rs) && rs[i+1] == '/' {
			for i < len(rs) && rs[i] != '\n' {
				i++
			}
			if i < len(rs) {
				b.WriteRune('\n')
			}
			continue
		}
		b.WriteRune(c)
	}
	s := []rune(b.String())
	var out strings.Builder
	quoted, escaped = false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quoted {
			out.WriteRune(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				quoted = false
			}
			continue
		}
		if c == '"' {
			quoted = true
			out.WriteRune(c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(s) && unicode.IsSpace(s[j]) {
				j++
			}
			if j < len(s) && (s[j] == '}' || s[j] == ']') {
				continue
			}
		}
		out.WriteRune(c)
	}
	return out.String()
}

func modelCostFromConfig(config *ModelCostConfig) types.ModelCost {
	var cost types.ModelCost
	if config == nil {
		return cost
	}
	if config.Input != nil {
		cost.Input = types.JsNumber(*config.Input)
	}
	if config.Output != nil {
		cost.Output = types.JsNumber(*config.Output)
	}
	if config.CacheRead != nil {
		cost.CacheRead = types.JsNumber(*config.CacheRead)
	}
	if config.CacheWrite != nil {
		cost.CacheWrite = types.JsNumber(*config.CacheWrite)
	}
	return cost
}

func modelInputsFromConfig(values []string) []types.ModelInput {
	if values == nil {
		return []types.ModelInput{types.ModelInputText}
	}
	inputs := make([]types.ModelInput, len(values))
	for i, value := range values {
		switch value {
		case "image":
			inputs[i] = types.ModelInputImage
		case "video":
			inputs[i] = types.ModelInputVideo
		case "audio":
			inputs[i] = types.ModelInputAudio
		case "file":
			inputs[i] = types.ModelInputFile
		default:
			inputs[i] = types.ModelInputText
		}
	}
	return inputs
}

func thinkingLevelMapFromConfig(values map[string]*string) (map[types.ModelThinkingLevel]*string, bool) {
	levels := make(map[types.ModelThinkingLevel]*string, len(values))
	for name, value := range values {
		level := types.ModelThinkingLevel(name)
		switch level {
		case types.ThinkingLevelOff, types.ThinkingLevelMinimal, types.ThinkingLevelLow, types.ThinkingLevelMedium, types.ThinkingLevelHigh, types.ThinkingLevelXhigh, types.ThinkingLevelMax:
		default:
			return nil, false
		}
		if value != nil {
			copyValue := *value
			value = &copyValue
		}
		levels[level] = value
	}
	return levels, true
}

func compatFromConfig(value json.RawMessage) *types.ModelCompat {
	if len(value) == 0 {
		return nil
	}
	var raw types.OrderedObject
	if json.Unmarshal(value, &raw) != nil {
		return nil
	}
	return &types.ModelCompat{Raw: raw}
}

func cloneOrderedObject(value types.OrderedObject) types.OrderedObject {
	cloned := types.NewOrderedObject()
	cloned.Keys = append(cloned.Keys, value.Keys...)
	for key, raw := range value.Values {
		cloned.Values[key] = append(json.RawMessage(nil), raw...)
	}
	return cloned
}

// MergeCompat gives override fields precedence while merging routing objects.
func MergeCompat(base, over *types.ModelCompat) *types.ModelCompat {
	if over == nil {
		return nil
	}
	merged := types.NewOrderedObject()
	if base != nil {
		merged = cloneOrderedObject(base.Raw)
	}
	for _, key := range over.Raw.Keys {
		value := over.Raw.Values[key]
		if key == "openRouterRouting" {
			if previous, ok := merged.Values[key]; ok {
				var existing, incoming types.OrderedObject
				if json.Unmarshal(previous, &existing) == nil && json.Unmarshal(value, &incoming) == nil {
					combined := cloneOrderedObject(existing)
					for _, subKey := range incoming.Keys {
						combined.Set(subKey, incoming.Values[subKey])
					}
					if encoded, err := json.Marshal(combined); err == nil {
						merged.Set(key, encoded)
						continue
					}
				}
			}
		}
		merged.Set(key, append(json.RawMessage(nil), value...))
	}
	return &types.ModelCompat{Raw: merged}
}

func cloneModel(model types.Model) types.Model {
	cloned := model
	if model.Input != nil {
		cloned.Input = append([]types.ModelInput{}, model.Input...)
	}
	if model.ThinkingLevelMap != nil {
		cloned.ThinkingLevelMap = make(map[types.ModelThinkingLevel]*string, len(model.ThinkingLevelMap))
		for level, value := range model.ThinkingLevelMap {
			if value != nil {
				copyValue := *value
				value = &copyValue
			}
			cloned.ThinkingLevelMap[level] = value
		}
	}
	if model.Featured != nil {
		value := *model.Featured
		cloned.Featured = &value
	}
	if model.Headers != nil {
		cloned.Headers = make(map[string]string, len(model.Headers))
		for key, value := range model.Headers {
			cloned.Headers[key] = value
		}
	}
	if model.Compat != nil {
		cloned.Compat = &types.ModelCompat{Raw: cloneOrderedObject(model.Compat.Raw)}
	}
	return cloned
}

func ApplyModelOverride(model *types.Model, over *ModelOverride) types.Model {
	result := cloneModel(*model)
	if over.Name != nil {
		result.Name = *over.Name
	}
	if over.Reasoning != nil {
		result.Reasoning = *over.Reasoning
	}
	if over.ThinkingLevelMap != nil {
		if incoming, ok := thinkingLevelMapFromConfig(over.ThinkingLevelMap); ok {
			if result.ThinkingLevelMap == nil {
				result.ThinkingLevelMap = make(map[types.ModelThinkingLevel]*string)
			}
			for level, value := range incoming {
				result.ThinkingLevelMap[level] = value
			}
		}
	}
	if over.Input != nil {
		result.Input = modelInputsFromConfig(over.Input)
	}
	if over.ContextWindow != nil {
		result.ContextWindow = *over.ContextWindow
	}
	if over.MaxTokens != nil {
		result.MaxTokens = *over.MaxTokens
		result.MaxTokensExplicit = true
	}
	if over.Cost != nil {
		if over.Cost.Input != nil {
			result.Cost.Input = types.JsNumber(*over.Cost.Input)
		}
		if over.Cost.Output != nil {
			result.Cost.Output = types.JsNumber(*over.Cost.Output)
		}
		if over.Cost.CacheRead != nil {
			result.Cost.CacheRead = types.JsNumber(*over.Cost.CacheRead)
		}
		if over.Cost.CacheWrite != nil {
			result.Cost.CacheWrite = types.JsNumber(*over.Cost.CacheWrite)
		}
	}
	overCompat := compatFromConfig(over.Compat)
	if len(over.Compat) > 0 || result.Compat != nil {
		result.Compat = MergeCompat(result.Compat, overCompat)
	}
	if over.Headers != nil {
		if result.Headers == nil {
			result.Headers = make(map[string]string)
		}
		for key, value := range over.Headers {
			result.Headers[key] = value
		}
	}
	return result
}

// LoadCustomModels parses custom models and provider/model overrides.
func LoadCustomModels(content string, builtInProviders func(string) bool, builtInDefaults func(string) (string, string, bool)) CustomModelsResult {
	config, err := ParseModelsConfig(content)
	if err != nil {
		message := err.Error()
		return CustomModelsResult{Error: &message}
	}
	if err = ValidateModelsConfig(config, builtInProviders); err != nil {
		message := err.Error()
		return CustomModelsResult{Error: &message}
	}
	result := CustomModelsResult{
		ProviderOverrides:      make(map[string]ProviderOverride),
		ProviderRequestConfigs: make(map[string]ProviderRequestConfig),
		ModelOverrides:         make(map[string]map[string]ModelOverride),
	}
	providers := make([]string, 0, len(config.Providers))
	for provider := range config.Providers {
		providers = append(providers, provider)
	}
	sort.Strings(providers)
	for _, providerName := range providers {
		provider := config.Providers[providerName]
		if provider.APIKey != nil || provider.Headers != nil || provider.AuthHeader != nil {
			result.ProviderRequestConfigs[providerName] = ProviderRequestConfig{
				APIKey: provider.APIKey, Headers: provider.Headers, AuthHeader: provider.AuthHeader,
			}
		}
		providerCompat := compatFromConfig(provider.Compat)
		if provider.BaseURL != nil || providerCompat != nil {
			result.ProviderOverrides[providerName] = ProviderOverride{BaseURL: provider.BaseURL, Compat: MergeCompat(nil, providerCompat)}
		}
		if provider.ModelOverrides != nil {
			result.ModelOverrides[providerName] = provider.ModelOverrides
		}
		if len(provider.Models) == 0 {
			continue
		}
		var defaultAPI, defaultURL string
		hasDefaults := false
		if builtInDefaults != nil {
			defaultAPI, defaultURL, hasDefaults = builtInDefaults(providerName)
		}
		for _, definition := range provider.Models {
			api := definition.API
			if api == nil {
				api = provider.API
			}
			if api == nil && hasDefaults {
				api = &defaultAPI
			}
			if api == nil {
				continue
			}
			baseURL := definition.BaseURL
			if baseURL == nil {
				baseURL = provider.BaseURL
			}
			if baseURL == nil && hasDefaults {
				baseURL = &defaultURL
			}
			if baseURL == nil {
				continue
			}
			name := definition.ID
			if definition.Name != nil {
				name = *definition.Name
			}
			reasoning := definition.Reasoning != nil && *definition.Reasoning
			var thinkingLevelMap map[types.ModelThinkingLevel]*string
			if definition.ThinkingLevelMap != nil {
				thinkingLevelMap, _ = thinkingLevelMapFromConfig(definition.ThinkingLevelMap)
			}
			contextWindow := uint64(128_000)
			if definition.ContextWindow != nil {
				contextWindow = *definition.ContextWindow
			}
			maxTokens := uint64(16_384)
			if definition.MaxTokens != nil {
				maxTokens = *definition.MaxTokens
			}
			result.Models = append(result.Models, types.Model{
				ID: definition.ID, Name: name, Api: *api, Provider: providerName, BaseURL: *baseURL,
				Reasoning: reasoning, ThinkingLevelMap: thinkingLevelMap,
				Input: modelInputsFromConfig(definition.Input), Cost: modelCostFromConfig(definition.Cost),
				ContextWindow: contextWindow, MaxTokens: maxTokens,
				MaxTokensExplicit: definition.MaxTokens != nil, Compat: MergeCompat(nil, providerCompat),
				Headers: definition.Headers,
			})
		}
	}
	return result
}
