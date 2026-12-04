package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
)

// activeSessionIDOf reads the active session identifier from a create payload.
func activeSessionIDOf(payload []byte) string {
	var value struct {
		ActiveSessionID string `json:"activeSessionId"`
	}
	if json.Unmarshal(payload, &value) != nil {
		return ""
	}
	return value.ActiveSessionID
}

// CreatePayloadRLMDepth parses the optional RLM depth limits without truncation.
func CreatePayloadRLMDepth(payload json.RawMessage) (*uint32, *uint32, error) {
	var values map[string]json.RawMessage
	if err := json.Unmarshal(payload, &values); err != nil {
		return nil, nil, err
	}
	parse := func(key string) (*uint32, error) {
		raw, ok := values[key]
		if !ok || string(raw) == "null" {
			return nil, nil
		}
		var number json.Number
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var decoded any
		if err := decoder.Decode(&decoded); err != nil {
			return nil, fmt.Errorf("create %s must be a non-negative integer", key)
		}
		number, ok = decoded.(json.Number)
		if !ok {
			return nil, fmt.Errorf("create %s must be a non-negative integer", key)
		}
		integer, err := number.Int64()
		if err != nil || integer < 0 || integer > math.MaxUint32 {
			return nil, fmt.Errorf("create %s must be a non-negative integer", key)
		}
		value := uint32(integer)
		return &value, nil
	}
	depth, err := parse("rlmDepth")
	if err != nil {
		return nil, nil, err
	}
	maxDepth, err := parse("rlmMaxDepth")
	return depth, maxDepth, err
}
