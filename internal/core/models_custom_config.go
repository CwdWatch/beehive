package core

import (
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
	"strings"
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
	Models            []types.Model
	ProviderOverrides map[string]ProviderOverride
	ModelOverrides    map[string]map[string]ModelOverride
	Error             *string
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
	for id, p := range c.Providers {
		if p.BaseURL == nil || strings.TrimSpace(*p.BaseURL) == "" {
			return fmt.Errorf("Provider %s is missing baseUrl", id)
		}
		if p.API == nil || strings.TrimSpace(*p.API) == "" {
			return fmt.Errorf("Provider %s is missing api", id)
		}
		for _, m := range p.Models {
			if strings.TrimSpace(m.ID) == "" {
				return fmt.Errorf("Provider %s contains a model without an id", id)
			}
			if m.ContextWindow != nil && *m.ContextWindow == 0 || m.MaxTokens != nil && *m.MaxTokens == 0 {
				return fmt.Errorf("Model %s has a zero token limit", m.ID)
			}
		}
		_ = builtin
	}
	return nil
}
