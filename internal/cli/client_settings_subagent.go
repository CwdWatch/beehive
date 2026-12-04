package cli

import (
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
	"path/filepath"
	"strings"
)

type ChildModelChoice struct {
	Selector  string `json:"selector"`
	Name      string `json:"name"`
	Allowed   bool   `json:"allowed"`
	Inherited bool   `json:"inherited"`
}
type ChildModelChoices struct {
	Policy ChildPolicy        `json:"policy"`
	Models []ChildModelChoice `json:"models"`
}
type GlobalModelChoices struct {
	Unrestricted bool               `json:"unrestricted"`
	Models       []ChildModelChoice `json:"models"`
}
type InheritedChildModels struct {
	Kind         string
	PatternCount int
}

func (v InheritedChildModels) MarshalJSON() ([]byte, error) {
	switch v.Kind {
	case "patterns":
		return json.Marshal(map[string]int{"Patterns": v.PatternCount})
	case "unreadable":
		return json.Marshal(map[string]any{"Unreadable": nil})
	default:
		return json.Marshal(map[string]any{"All": nil})
	}
}

type ChildPolicy struct {
	ModelRules *int                      `json:"modelRules,omitempty"`
	Inherited  InheritedChildModels      `json:"inherited"`
	Effort     *types.ModelThinkingLevel `json:"effort,omitempty"`
}
type ModelCatalogItem struct{ Provider, ID, Name string }

// ModelChoices lists every catalog model while retaining both inherited and effective policy state.
func ModelChoices(catalog []ModelCatalogItem, globalRules, overrideRules []string, unrestricted bool) []ChildModelChoice {
	result := make([]ChildModelChoice, 0, len(catalog))
	for _, model := range catalog {
		selector := model.Provider + "/" + model.ID
		inherited := unrestricted || matchesModelRules(selector, globalRules)
		allowed := inherited
		if overrideRules != nil {
			allowed = matchesModelRules(selector, overrideRules)
		}
		result = append(result, ChildModelChoice{Selector: selector, Name: model.Name, Allowed: allowed, Inherited: inherited})
	}
	// Stable selector order makes the settings editor deterministic.
	for i := 1; i < len(result); i++ {
		for j := i; j > 0 && result[j].Selector < result[j-1].Selector; j-- {
			result[j], result[j-1] = result[j-1], result[j]
		}
	}
	out := result[:0]
	for _, v := range result {
		if len(out) == 0 || out[len(out)-1].Selector != v.Selector {
			out = append(out, v)
		}
	}
	return out
}
func matchesModelRules(selector string, rules []string) bool {
	for _, rule := range rules {
		ok, e := filepath.Match(strings.ToLower(rule), strings.ToLower(selector))
		if e == nil && ok {
			return true
		}
		if strings.EqualFold(rule, selector) {
			return true
		}
	}
	return false
}
func (p ChildPolicy) String() string {
	if p.ModelRules == nil {
		return "inherited"
	}
	return fmt.Sprintf("%d model rules", *p.ModelRules)
}
