package types

type JsonMap = OrderedObject

// JsNumber matches the JavaScript number wire contract. encoding/json emits integral
// floating-point values without a decimal suffix and rejects non-finite values.
type JsNumber float64

func (n JsNumber) AsFloat64() float64 { return float64(n) }
