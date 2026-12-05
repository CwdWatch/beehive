package models

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/types"
)

// CompiledModels returns a deep copy of the immutable client catalog.
func CompiledModels() []Model {
	var out []Model
	for _, provider := range ai.GetProviders() {
		for _, source := range ai.GetModels(provider) {
			out = append(out, *source)
			model := &out[len(out)-1]
			model.Input = append([]types.ModelInput(nil), source.Input...)
			if source.ThinkingLevelMap != nil {
				model.ThinkingLevelMap = make(map[types.ModelThinkingLevel]*string, len(source.ThinkingLevelMap))
				for level, value := range source.ThinkingLevelMap {
					if value != nil {
						copyValue := *value
						model.ThinkingLevelMap[level] = &copyValue
					} else {
						model.ThinkingLevelMap[level] = nil
					}
				}
			}
			if source.Featured != nil {
				value := *source.Featured
				model.Featured = &value
			}
			if source.Headers != nil {
				model.Headers = make(map[string]string, len(source.Headers))
				for key, value := range source.Headers {
					model.Headers[key] = value
				}
			}
			if source.Compat != nil {
				raw := types.NewOrderedObject()
				raw.Keys = append(raw.Keys, source.Compat.Raw.Keys...)
				for key, value := range source.Compat.Raw.Values {
					raw.Values[key] = append(json.RawMessage(nil), value...)
				}
				model.Compat = &types.ModelCompat{Raw: raw}
			}
		}
	}
	return out
}
