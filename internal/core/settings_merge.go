package core

import (
	"bytes"
	"encoding/json"

	"github.com/csmoke66/beehive/internal/types"
)

// DeepMerge overlays settings, recursively merging object values and replacing other values.
func DeepMerge(base, overrides Settings) Settings {
	a, _ := json.Marshal(base)
	b, _ := json.Marshal(overrides)
	var left, right any
	leftDecoder := json.NewDecoder(bytes.NewReader(a))
	leftDecoder.UseNumber()
	_ = leftDecoder.Decode(&left)
	rightDecoder := json.NewDecoder(bytes.NewReader(b))
	rightDecoder.UseNumber()
	_ = rightDecoder.Decode(&right)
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
		_, baseIsObject := left[key].(map[string]any)
		_, overrideIsObject := value.(map[string]any)
		if baseIsObject && overrideIsObject {
			left[key] = mergeSettingsValue(left[key], value)
		} else {
			left[key] = value
		}
	}
	return left
}

func migrateSettingsDocument(document *types.OrderedObject) {
	if queueMode, ok := document.Values["queueMode"]; ok {
		deleteSettingsField(document, "queueMode")
		if _, exists := document.Values["steeringMode"]; !exists {
			document.Set("steeringMode", queueMode)
		}
	}
	if _, exists := document.Values["transport"]; !exists {
		if websockets, ok := document.Values["websockets"]; ok {
			deleteSettingsField(document, "websockets")
			var decoded any
			if json.Unmarshal(websockets, &decoded) == nil {
				if enabled, isBoolean := decoded.(bool); isBoolean {
					transport := "sse"
					if enabled {
						transport = "websocket"
					}
					document.Set("transport", json.RawMessage(`"`+transport+`"`))
				}
			}
		}
	}
	if skills, ok := document.Values["skills"]; ok {
		var skillsObject types.OrderedObject
		if json.Unmarshal(skills, &skillsObject) == nil {
			deleteSettingsField(document, "skills")
			if enabled, exists := skillsObject.Values["enableSkillCommands"]; exists {
				deleteSettingsField(&skillsObject, "enableSkillCommands")
				if _, topLevelExists := document.Values["enableSkillCommands"]; !topLevelExists {
					document.Set("enableSkillCommands", enabled)
				}
			}
			if directories, exists := skillsObject.Values["customDirectories"]; exists {
				var array []json.RawMessage
				if json.Unmarshal(directories, &array) == nil && len(array) != 0 {
					document.Set("skills", directories)
				}
			}
		}
	}
	if retry, ok := document.Values["retry"]; ok {
		var retryObject types.OrderedObject
		if json.Unmarshal(retry, &retryObject) == nil {
			if maxDelay, exists := retryObject.Values["maxDelayMs"]; exists {
				deleteSettingsField(&retryObject, "maxDelayMs")
				var decoded any
				if json.Unmarshal(maxDelay, &decoded) == nil {
					if _, isNumber := decoded.(float64); isNumber {
						provider, exists := retryObject.Values["provider"]
						var providerObject types.OrderedObject
						if !exists {
							providerObject = types.NewOrderedObject()
						} else if json.Unmarshal(provider, &providerObject) != nil {
							providerObject = types.OrderedObject{}
						}
						if providerObject.Values != nil {
							if _, alreadySet := providerObject.Values["maxRetryDelayMs"]; !alreadySet {
								providerObject.Set("maxRetryDelayMs", maxDelay)
								providerJSON, _ := json.Marshal(providerObject)
								retryObject.Set("provider", providerJSON)
							}
						}
					}
				}
			}
			retryJSON, _ := json.Marshal(retryObject)
			document.Set("retry", retryJSON)
		}
	}
	if telemetry, ok := document.Values["telemetry"]; ok {
		var decoded any
		if json.Unmarshal(telemetry, &decoded) == nil {
			if enabled, isBoolean := decoded.(bool); isBoolean {
				value, _ := json.Marshal(struct {
					Enabled bool `json:"enabled"`
				}{Enabled: enabled})
				document.Set("telemetry", value)
			} else {
				var object types.OrderedObject
				if json.Unmarshal(telemetry, &object) != nil {
					deleteSettingsField(document, "telemetry")
				}
			}
		}
	}
	if markdown, ok := document.Values["markdown"]; ok {
		var object types.OrderedObject
		if json.Unmarshal(markdown, &object) != nil {
			deleteSettingsField(document, "markdown")
		}
	}
}

func deleteSettingsField(object *types.OrderedObject, key string) {
	delete(object.Values, key)
	for i, current := range object.Keys {
		if current == key {
			object.Keys = append(object.Keys[:i], object.Keys[i+1:]...)
			return
		}
	}
}
