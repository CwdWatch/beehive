package core

import "encoding/json"

// DeepMerge overlays settings, recursively merging object values and replacing other values.
func DeepMerge(base, overrides Settings) Settings {
	a, _ := json.Marshal(base)
	b, _ := json.Marshal(overrides)
	var left, right any
	_ = json.Unmarshal(a, &left)
	_ = json.Unmarshal(b, &right)
	merged := mergeSettingsValue(left, right)
	data, _ := json.Marshal(merged)
	return FromValueLenient(data)
}

func mergeSettingsValue(base, override any) any {
	right, ok := override.(map[string]any)
	if !ok {
		if override == nil {
			return base
		}
		return override
	}
	left, ok := base.(map[string]any)
	if !ok {
		left = map[string]any{}
	}
	for key, value := range right {
		if value == nil {
			continue
		}
		if _, nested := value.(map[string]any); nested {
			left[key] = mergeSettingsValue(left[key], value)
		} else {
			left[key] = value
		}
	}
	return left
}
