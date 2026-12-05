package core

import (
	"encoding/json"
	"fmt"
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

func ParseModelsConfig(content string) (ModelsConfig, error) {
	var c ModelsConfig
	e := json.Unmarshal([]byte(StripJSONComments(content)), &c)
	if e != nil {
		return c, fmt.Errorf("Invalid models.json: %w", e)
	}
	return c, nil
}
func ValidateModelsConfig(c ModelsConfig, builtin func(string) bool) error {
	for providerName, p := range c.Providers {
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
