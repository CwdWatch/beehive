package core

import (
	"bytes"
	"encoding/json"
	"sort"

	"github.com/csmoke66/beehive/internal/types"
)

type harnessEntryJSONOrder struct {
	Reference, Arguments, Metadata json.RawMessage
}

func (entry *HarnessEntry) UnmarshalJSON(data []byte) error {
	type plain HarnessEntry
	var decoded plain
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&decoded); err != nil {
		return err
	}
	var order struct {
		Reference json.RawMessage `json:"reference"`
		Arguments json.RawMessage `json:"arguments"`
		Metadata  json.RawMessage `json:"metadata"`
	}
	if err := json.Unmarshal(data, &order); err != nil {
		return err
	}
	*entry = HarnessEntry(decoded)
	entry.jsonOrder = harnessEntryJSONOrder{order.Reference, order.Arguments, order.Metadata}
	return nil
}

func (entry HarnessEntry) MarshalJSON() ([]byte, error) {
	type plain HarnessEntry
	data, err := json.Marshal(plain(entry))
	if err != nil {
		return nil, err
	}
	var object types.OrderedObject
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, err
	}
	for _, field := range []struct {
		name     string
		value    map[string]any
		original json.RawMessage
	}{
		{"reference", entry.Reference, entry.jsonOrder.Reference},
		{"arguments", entry.Arguments, entry.jsonOrder.Arguments},
		{"metadata", entry.Metadata, entry.jsonOrder.Metadata},
	} {
		value, err := marshalHarnessOrderedValue(field.value, field.original)
		if err != nil {
			return nil, err
		}
		object.Set(field.name, value)
	}
	return json.Marshal(object)
}

func marshalHarnessOrderedValue(value any, original json.RawMessage) (json.RawMessage, error) {
	switch value := value.(type) {
	case map[string]any:
		if value == nil {
			return json.Marshal(nil)
		}
		var previous types.OrderedObject
		_ = json.Unmarshal(original, &previous)
		result := types.NewOrderedObject()
		keys := append([]string(nil), previous.Keys...)
		var added []string
		for key := range value {
			if _, found := previous.Values[key]; !found {
				added = append(added, key)
			}
		}
		sort.Strings(added)
		keys = append(keys, added...)
		for _, key := range keys {
			item, found := value[key]
			if !found {
				continue
			}
			encoded, err := marshalHarnessOrderedValue(item, previous.Values[key])
			if err != nil {
				return nil, err
			}
			result.Set(key, encoded)
		}
		return json.Marshal(result)
	case []any:
		var previous []json.RawMessage
		_ = json.Unmarshal(original, &previous)
		result := make([]json.RawMessage, len(value))
		for i, item := range value {
			var raw json.RawMessage
			if i < len(previous) {
				raw = previous[i]
			}
			encoded, err := marshalHarnessOrderedValue(item, raw)
			if err != nil {
				return nil, err
			}
			result[i] = encoded
		}
		return json.Marshal(result)
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		return types.NormalizeSerdeJSONValue(encoded)
	}
}
