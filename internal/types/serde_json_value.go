package types

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
)

// ValidateSerdeJSONNumbers checks every number, even values hidden by duplicate keys.
// The caller must separately check that the input contains exactly one JSON value.
func ValidateSerdeJSONNumbers(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if number, ok := token.(json.Number); ok {
			if _, _, _, err := ParseSerdeJSONNumber(string(number)); err != nil {
				return err
			}
		}
	}
}

// NormalizeSerdeJSONValue canonicalizes a valid, nonempty JSON value as serde_json
// does, retaining the first position of duplicate keys and replacing their values.
// Validate numbers before calling if duplicate keys may hide invalid numbers.
func NormalizeSerdeJSONValue(raw json.RawMessage) (json.RawMessage, error) {
	switch raw[0] {
	case '{':
		var object OrderedObject
		if err := json.Unmarshal(raw, &object); err != nil {
			return nil, err
		}
		for _, key := range object.Keys {
			value, err := NormalizeSerdeJSONValue(object.Values[key])
			if err != nil {
				return nil, err
			}
			object.Values[key] = value
		}
		return json.Marshal(object)
	case '[':
		var values []json.RawMessage
		if err := json.Unmarshal(raw, &values); err != nil {
			return nil, err
		}
		for i, value := range values {
			var err error
			values[i], err = NormalizeSerdeJSONValue(value)
			if err != nil {
				return nil, err
			}
		}
		return json.Marshal(values)
	case '"':
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		return json.Marshal(value)
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		kind, integer, value, err := ParseSerdeJSONNumber(string(raw))
		if err != nil {
			return nil, err
		}
		if kind == 'f' {
			return json.RawMessage(formatSerdeJSONFloat(value)), nil
		}
		if kind == 'i' {
			return json.RawMessage("-" + strconv.FormatUint(integer, 10)), nil
		}
		return json.RawMessage(strconv.FormatUint(integer, 10)), nil
	default:
		return raw, nil
	}
}
