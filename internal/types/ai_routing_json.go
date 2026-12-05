package types

import (
	"bytes"
	"encoding/json"
	"fmt"
)

func unmarshalRoutingObject(raw []byte, value any) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return fmt.Errorf("routing value must be an object")
	}
	return json.Unmarshal(raw, value)
}

func (v *OpenRouterRouting) UnmarshalJSON(raw []byte) error {
	type alias OpenRouterRouting
	return unmarshalRoutingObject(raw, (*alias)(v))
}

func (v *OpenRouterMaxPrice) UnmarshalJSON(raw []byte) error {
	type alias OpenRouterMaxPrice
	return unmarshalRoutingObject(raw, (*alias)(v))
}

func (v *VercelGatewayRouting) UnmarshalJSON(raw []byte) error {
	type alias VercelGatewayRouting
	return unmarshalRoutingObject(raw, (*alias)(v))
}

func (v DataCollection) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), string(DataCollectionDeny), string(DataCollectionAllow))
}
func (v *DataCollection) UnmarshalJSON(raw []byte) error {
	x, e := decodeWireEnum(raw, string(DataCollectionDeny), string(DataCollectionAllow))
	*v = DataCollection(x)
	return e
}

func (v OpenRouterSort) MarshalJSON() ([]byte, error) {
	if v.Metric != nil {
		if v.By != nil || v.Partition != nil {
			return nil, fmt.Errorf("OpenRouter sort cannot combine metric and detail fields")
		}
		return json.Marshal(*v.Metric)
	}
	m := map[string]string{}
	if v.By != nil {
		m["by"] = *v.By
	}
	if v.Partition != nil {
		m["partition"] = *v.Partition
	}
	return json.Marshal(m)
}
func (v *OpenRouterSort) UnmarshalJSON(raw []byte) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '"' {
		var metric string
		if err := json.Unmarshal(raw, &metric); err != nil {
			return err
		}
		v.Metric = &metric
		v.By = nil
		v.Partition = nil
		return nil
	}
	if len(raw) == 0 || raw[0] != '{' {
		return fmt.Errorf("OpenRouter sort must be a string or object")
	}
	var detail struct {
		By        *string `json:"by"`
		Partition *string `json:"partition"`
	}
	if err := json.Unmarshal(raw, &detail); err != nil {
		return err
	}
	v.Metric = nil
	v.By = detail.By
	v.Partition = detail.Partition
	return nil
}
func (v NumOrString) MarshalJSON() ([]byte, error) {
	if (v.Number == nil) == (v.String == nil) {
		return nil, fmt.Errorf("NumOrString must contain exactly one value")
	}
	if v.Number != nil {
		return json.Marshal(*v.Number)
	}
	return json.Marshal(*v.String)
}
func (v *NumOrString) UnmarshalJSON(raw []byte) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
		v.String = &s
		v.Number = nil
		return nil
	}
	var n JsNumber
	if err := json.Unmarshal(raw, &n); err != nil {
		return err
	}
	v.Number = &n
	v.String = nil
	return nil
}
func (v OpenRouterThreshold) MarshalJSON() ([]byte, error) {
	if v.Scalar != nil {
		if v.P50 != nil || v.P75 != nil || v.P90 != nil || v.P99 != nil {
			return nil, fmt.Errorf("OpenRouter threshold cannot combine scalar and percentiles")
		}
		return json.Marshal(*v.Scalar)
	}
	m := map[string]*JsNumber{}
	if v.P50 != nil {
		m["p50"] = v.P50
	}
	if v.P75 != nil {
		m["p75"] = v.P75
	}
	if v.P90 != nil {
		m["p90"] = v.P90
	}
	if v.P99 != nil {
		m["p99"] = v.P99
	}
	return json.Marshal(m)
}
func (v *OpenRouterThreshold) UnmarshalJSON(raw []byte) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && bytes.ContainsRune([]byte("-0123456789"), rune(raw[0])) {
		var n JsNumber
		if err := json.Unmarshal(raw, &n); err != nil {
			return err
		}
		v.Scalar = &n
		v.P50 = nil
		v.P75 = nil
		v.P90 = nil
		v.P99 = nil
		return nil
	}
	if len(raw) == 0 || raw[0] != '{' {
		return fmt.Errorf("OpenRouter threshold must be a number or object")
	}
	var p struct {
		P50 *JsNumber `json:"p50"`
		P75 *JsNumber `json:"p75"`
		P90 *JsNumber `json:"p90"`
		P99 *JsNumber `json:"p99"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	v.Scalar = nil
	v.P50 = p.P50
	v.P75 = p.P75
	v.P90 = p.P90
	v.P99 = p.P99
	return nil
}
