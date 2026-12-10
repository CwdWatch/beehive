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
	return FromValueLenient(mergeSettingsValue(a, b))
}

func mergeSettingsValue(base, override json.RawMessage) json.RawMessage {
	if bytes.Equal(bytes.TrimSpace(override), []byte("null")) {
		return base
	}
	var left, right types.OrderedObject
	if json.Unmarshal(base, &left) != nil || json.Unmarshal(override, &right) != nil {
		return override
	}
	for _, key := range right.Keys {
		value := right.Values[key]
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			continue
		}
		if existing, ok := left.Values[key]; ok {
			left.Set(key, mergeSettingsValue(existing, value))
		} else {
			left.Set(key, value)
		}
	}
	merged, _ := json.Marshal(left)
	return merged
}

func migrateSettingsDocument(document *types.OrderedObject) {
	if queueMode, ok := document.Values["queueMode"]; ok {
		swapRemoveSettingsField(document, "queueMode")
		if _, exists := document.Values["steeringMode"]; !exists {
			document.Set("steeringMode", queueMode)
		}
	}
	if _, exists := document.Values["transport"]; !exists {
		if websockets, ok := document.Values["websockets"]; ok {
			swapRemoveSettingsField(document, "websockets")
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
		swapRemoveSettingsField(document, "skills")
		var skillsObject types.OrderedObject
		if json.Unmarshal(skills, &skillsObject) == nil {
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
		} else {
			document.Set("skills", skills)
		}
	}
	if retry, ok := document.Values["retry"]; ok {
		var retryObject types.OrderedObject
		if json.Unmarshal(retry, &retryObject) == nil {
			if maxDelay, exists := retryObject.Values["maxDelayMs"]; exists {
				swapRemoveSettingsField(&retryObject, "maxDelayMs")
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
	if markdown, ok := document.Values["markdown"]; ok {
		var object types.OrderedObject
		if json.Unmarshal(markdown, &object) != nil {
			swapRemoveSettingsField(document, "markdown")
		}
	}
}

// serde_json's preserve_order Map::remove swaps in the last key.
func swapRemoveSettingsField(object *types.OrderedObject, key string) {
	delete(object.Values, key)
	for i, current := range object.Keys {
		if current == key {
			last := len(object.Keys) - 1
			object.Keys[i] = object.Keys[last]
			object.Keys = object.Keys[:last]
			return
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
