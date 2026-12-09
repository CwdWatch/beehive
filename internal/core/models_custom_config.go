package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"github.com/csmoke66/beehive/internal/types"
)

type ModelCostConfig struct {
	Input      *float64 `json:"input,omitempty"`
	Output     *float64 `json:"output,omitempty"`
	CacheRead  *float64 `json:"cacheRead,omitempty"`
	CacheWrite *float64 `json:"cacheWrite,omitempty"`
}
type ModelDefinition struct {
	ID               string             `json:"id"`
	Name             *string            `json:"name,omitempty"`
	API              *string            `json:"api,omitempty"`
	BaseURL          *string            `json:"baseUrl,omitempty"`
	Reasoning        *bool              `json:"reasoning,omitempty"`
	ThinkingLevelMap map[string]*string `json:"thinkingLevelMap,omitempty"`
	Input            []string           `json:"input,omitempty"`
	Cost             *ModelCostConfig   `json:"cost,omitempty"`
	ContextWindow    *uint64            `json:"contextWindow,omitempty"`
	MaxTokens        *uint64            `json:"maxTokens,omitempty"`
	Headers          map[string]string  `json:"headers,omitempty"`
	Compat           json.RawMessage    `json:"compat,omitempty"`
}
type ModelOverride struct {
	Name             *string            `json:"name,omitempty"`
	Reasoning        *bool              `json:"reasoning,omitempty"`
	ThinkingLevelMap map[string]*string `json:"thinkingLevelMap,omitempty"`
	Input            []string           `json:"input,omitempty"`
	Cost             *ModelCostConfig   `json:"cost,omitempty"`
	ContextWindow    *uint64            `json:"contextWindow,omitempty"`
	MaxTokens        *uint64            `json:"maxTokens,omitempty"`
	Headers          map[string]string  `json:"headers,omitempty"`
	Compat           json.RawMessage    `json:"compat,omitempty"`
}
type ProviderConfig struct {
	Name           *string                  `json:"name,omitempty"`
	BaseURL        *string                  `json:"baseUrl,omitempty"`
	APIKey         *string                  `json:"apiKey,omitempty"`
	API            *string                  `json:"api,omitempty"`
	Headers        map[string]string        `json:"headers,omitempty"`
	Compat         json.RawMessage          `json:"compat,omitempty"`
	AuthHeader     *bool                    `json:"authHeader,omitempty"`
	Models         []ModelDefinition        `json:"models,omitempty"`
	ModelOverrides map[string]ModelOverride `json:"modelOverrides,omitempty"`
}
type ModelsConfig struct {
	Providers map[string]ProviderConfig `json:"providers"`
}
type CustomModelsResult struct {
	Models                 []types.Model
	ProviderOverrides      map[string]ProviderOverride
	ProviderRequestConfigs map[string]ProviderRequestConfig
	ModelOverrides         map[string]map[string]ModelOverride
	Error                  *string
}
type ProviderOverride struct {
	BaseURL *string
	Compat  *types.ModelCompat
}

// modelJSONSchema describes struct fields; map and slice values retain their own semantics.
type modelJSONSchema struct {
	fields map[string]*modelJSONSchema
	values *modelJSONSchema
	array  *modelJSONSchema
}

var modelCostSchema = &modelJSONSchema{fields: map[string]*modelJSONSchema{
	"input": nil, "output": nil, "cacheRead": nil, "cacheWrite": nil,
}}
var modelFields = map[string]*modelJSONSchema{
	"name": nil, "reasoning": nil, "thinkingLevelMap": nil, "input": nil,
	"cost": modelCostSchema, "contextWindow": nil, "maxTokens": nil,
	"headers": nil, "compat": nil,
}
var modelOverrideSchema = &modelJSONSchema{fields: modelFields}
var modelDefinitionSchema = &modelJSONSchema{fields: func() map[string]*modelJSONSchema {
	fields := make(map[string]*modelJSONSchema, len(modelFields)+3)
	for name, schema := range modelFields {
		fields[name] = schema
	}
	fields["id"], fields["api"], fields["baseUrl"] = nil, nil, nil
	return fields
}()}
var providerSchema = &modelJSONSchema{fields: map[string]*modelJSONSchema{
	"name": nil, "baseUrl": nil, "apiKey": nil, "api": nil, "headers": nil,
	"compat": nil, "authHeader": nil,
	"models":         {array: modelDefinitionSchema},
	"modelOverrides": {values: modelOverrideSchema},
}}
var modelsConfigSchema = &modelJSONSchema{fields: map[string]*modelJSONSchema{
	"providers": {values: providerSchema},
}}

// cleanModelsConfigJSON applies serde's exact field matching and duplicate-field
// rules to structs, while leaving unknown fields and ordinary map keys alone.
func cleanModelsConfigJSON(raw []byte, schema *modelJSONSchema) ([]byte, error) {
	if schema == nil {
		return raw, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return raw, nil
	}
	if schema.array != nil && trimmed[0] == '[' {
		var values []json.RawMessage
		if err := json.Unmarshal(raw, &values); err != nil {
			return nil, err
		}
		for i, value := range values {
			cleaned, err := cleanModelsConfigJSON(value, schema.array)
			if err != nil {
				return nil, err
			}
			values[i] = cleaned
		}
		return json.Marshal(values)
	}
	if trimmed[0] != '{' || (schema.fields == nil && schema.values == nil) {
		return raw, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	fields := make(map[string]json.RawMessage)
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		name := token.(string)
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		child := schema.values
		if schema.fields != nil {
			var known bool
			child, known = schema.fields[name]
			if !known {
				continue
			}
			if _, duplicate := fields[name]; duplicate {
				return nil, fmt.Errorf("duplicate field %q", name)
			}
		}
		cleaned, err := cleanModelsConfigJSON(value, child)
		if err != nil {
			return nil, err
		}
		fields[name] = cleaned
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	// Verify no trailing JSON value was discarded by rebuilding the object.
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("trailing JSON value")
		}
		return nil, err
	}
	return json.Marshal(fields)
}

func ParseModelsConfig(content string) (ModelsConfig, error) {
	var c ModelsConfig
	cleaned, e := cleanModelsConfigJSON([]byte(StripJSONComments(content)), modelsConfigSchema)
	if e == nil {
		e = json.Unmarshal(cleaned, &c)
	}
	if e != nil {
		return c, fmt.Errorf("Invalid models.json: %w", e)
	}
	return c, nil
}
func ValidateModelsConfig(c ModelsConfig, builtin func(string) bool) error {
	for providerName, p := range c.Providers {
		switch providerName {
		case "openai", "openai-codex", "anthropic", "deepseek", "openrouter", "orcarouter":
		default:
			return fmt.Errorf("Provider %q is no longer supported. Supported providers: openai, openai-codex, anthropic, deepseek, openrouter, orcarouter.", providerName)
		}
		isBuiltin := false
		if builtin != nil {
			isBuiltin = builtin(providerName)
		}
		hasOverrides := len(p.ModelOverrides) > 0
		if len(p.Models) == 0 {
			if p.BaseURL == nil && p.Headers == nil && len(p.Compat) == 0 && !hasOverrides {
				return fmt.Errorf("Provider %s: must specify \"baseUrl\", \"headers\", \"compat\", \"modelOverrides\", or \"models\".", providerName)
			}
		} else if !isBuiltin {
			if p.BaseURL == nil {
				return fmt.Errorf("Provider %s: \"baseUrl\" is required when defining custom models.", providerName)
			}
			if p.APIKey == nil {
				return fmt.Errorf("Provider %s: \"apiKey\" is required when defining custom models.", providerName)
			}
		}
		for _, m := range p.Models {
			if p.API == nil && m.API == nil && !isBuiltin {
				return fmt.Errorf("Provider %s, model %s: no \"api\" specified. Set at provider or model level.", providerName, m.ID)
			}
			if m.ID == "" {
				return fmt.Errorf("Provider %s: model missing \"id\"", providerName)
			}
			if m.ContextWindow != nil && *m.ContextWindow == 0 {
				return fmt.Errorf("Provider %s, model %s: invalid contextWindow", providerName, m.ID)
			}
			if m.MaxTokens != nil && *m.MaxTokens == 0 {
				return fmt.Errorf("Provider %s, model %s: invalid maxTokens", providerName, m.ID)
			}
		}
	}
	return nil
}
