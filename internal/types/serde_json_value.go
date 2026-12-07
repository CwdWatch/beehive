package types

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
)

// LiteralSerdeJSONEscapes restores literal HTML and Unicode separators in encoded JSON.
// It modifies the supplied buffer and preserves escaped backslashes.
func LiteralSerdeJSONEscapes(data []byte) []byte {
	first := bytes.IndexByte(data, '\\')
	if first == -1 {
		return data
	}
	out := data[:first]
	for i := first; i < len(data); {
		if data[i] != '\\' {
			out = append(out, data[i])
			i++
			continue
		}
		if i+6 <= len(data) {
			var literal string
			switch string(data[i : i+6]) {
			case `\u003c`, `\u003C`:
				literal = "<"
			case `\u003e`, `\u003E`:
				literal = ">"
			case `\u0026`:
				literal = "&"
			case `\u2028`:
				literal = "\u2028"
			case `\u2029`:
				literal = "\u2029"
			}
			if literal != "" {
				out = append(out, literal...)
				i += 6
				continue
			}
		}
		// Copy the complete escape so a literal backslash never starts a match.
		out = append(out, data[i:i+2]...)
		i += 2
	}
	return out
}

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
			return json.RawMessage(FormatSerdeJSONFloat(value)), nil
		}
		if kind == 'i' {
			return json.RawMessage("-" + strconv.FormatUint(integer, 10)), nil
		}
		return json.RawMessage(strconv.FormatUint(integer, 10)), nil
	default:
		return raw, nil
	}
}
