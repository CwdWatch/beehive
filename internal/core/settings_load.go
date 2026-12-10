package core

import (
	"encoding/json"
	"reflect"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

var settingsKnownFields = func() map[string]bool {
	wire := reflect.TypeFor[settingsWire]()
	known := make(map[string]bool, wire.NumField())
	for i := 0; i < wire.NumField(); i++ {
		key, _, _ := strings.Cut(wire.Field(i).Tag.Get("json"), ",")
		known[key] = true
	}
	return known
}()

// FromValueLenient parses valid fields independently and drops malformed known fields.
func FromValueLenient(raw json.RawMessage) Settings {
	var obj types.OrderedObject
	if json.Unmarshal(raw, &obj) != nil {
		return Settings{}
	}
	filtered := types.NewOrderedObject()
	for _, key := range obj.Keys {
		value := obj.Values[key]
		if !settingsKnownFields[key] {
			filtered.Set(key, value)
			continue
		}
		var candidate Settings
		if json.Unmarshal(mustObject(key, value), &candidate) == nil {
			filtered.Set(key, value)
		}
	}
	data, _ := json.Marshal(filtered)
	var result Settings
	_ = json.Unmarshal(data, &result)
	return result
}

func migrateAndLoadSettings(raw string) (Settings, *types.OrderedObject, error) {
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return Settings{}, nil, err
	}
	if _, isObject := value.(map[string]any); !isObject {
		return FromValueLenient(json.RawMessage(raw)), nil, nil
	}
	var document types.OrderedObject
	if err := json.Unmarshal([]byte(raw), &document); err != nil {
		return Settings{}, nil, err
	}
	migrateSettingsDocument(&document)
	data, _ := json.Marshal(document)
	return FromValueLenient(data), &document, nil
}

func mustObject(key string, value json.RawMessage) []byte {
	b, _ := json.Marshal(map[string]json.RawMessage{key: value})
	return b
}
