package types

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
)

type JsonMap = OrderedObject

// JsNumber preserves JavaScript's safe-integer wire form and rejects non-finite values.
type JsNumber float64

func (n JsNumber) AsFloat64() float64 { return float64(n) }

func (n JsNumber) MarshalJSON() ([]byte, error) {
	value := float64(n)
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil, fmt.Errorf("JavaScript number must be finite")
	}
	if math.Trunc(value) == value && math.Abs(value) < 9_007_199_254_740_992 {
		return json.Marshal(int64(value))
	}
	return json.Marshal(value)
}

func (n *JsNumber) UnmarshalJSON(raw []byte) error {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return fmt.Errorf("JavaScript number cannot be null")
	}
	var value float64
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return fmt.Errorf("JavaScript number must be finite")
	}
	*n = JsNumber(value)
	return nil
}
