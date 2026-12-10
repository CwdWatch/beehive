package cli

import (
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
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

func (p ChildPolicy) String() string {
	if p.ModelRules == nil {
		return "inherited"
	}
	return fmt.Sprintf("%d model rules", *p.ModelRules)
}
