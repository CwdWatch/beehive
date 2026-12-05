package types

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
)

type JsonMap = OrderedObject

// JsNumber matches the JavaScript number wire contract. encoding/json emits integral
// floating-point values without a decimal suffix and rejects non-finite values.
type JsNumber float64

func (n JsNumber) AsFloat64() float64 { return float64(n) }

func (n JsNumber) MarshalJSON() ([]byte, error) {
	if math.IsNaN(float64(n)) || math.IsInf(float64(n), 0) {
		return nil, fmt.Errorf("JavaScript number must be finite")
	}
	return json.Marshal(float64(n))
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
