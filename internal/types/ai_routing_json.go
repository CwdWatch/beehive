package types

import (
	"encoding/json"
	"fmt"
)

func (v OpenRouterSort) MarshalJSON() ([]byte, error) {
	if v.Metric != nil {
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
func (v *OpenRouterSort) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		v.Metric = &s
		return nil
	}
	var m struct {
		By        *string `json:"by"`
		Partition *string `json:"partition"`
	}
	if e := json.Unmarshal(b, &m); e != nil {
		return e
	}
	v.Metric = nil
	v.By = m.By
	v.Partition = m.Partition
	return nil
}
func (v NumOrString) MarshalJSON() ([]byte, error) {
	if v.Number != nil {
		return json.Marshal(*v.Number)
	}
	if v.String != nil {
		return json.Marshal(*v.String)
	}
	return nil, fmt.Errorf("NumOrString has no value")
}
func (v *NumOrString) UnmarshalJSON(b []byte) error {
	var s string
	if len(b) > 0 && b[0] == '"' {
		if e := json.Unmarshal(b, &s); e != nil {
			return e
		}
		v.String = &s
		v.Number = nil
		return nil
	}
	var n JsNumber
	if e := json.Unmarshal(b, &n); e != nil {
		return e
	}
	v.Number = &n
	v.String = nil
	return nil
}
func (v OpenRouterThreshold) MarshalJSON() ([]byte, error) {
	if v.Scalar != nil {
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
func (v *OpenRouterThreshold) UnmarshalJSON(b []byte) error {
	var n JsNumber
	if json.Unmarshal(b, &n) == nil {
		v.Scalar = &n
		return nil
	}
	var m struct {
		P50 *JsNumber `json:"p50"`
		P75 *JsNumber `json:"p75"`
		P90 *JsNumber `json:"p90"`
		P99 *JsNumber `json:"p99"`
	}
	if e := json.Unmarshal(b, &m); e != nil {
		return e
	}
	v.Scalar = nil
	v.P50 = m.P50
	v.P75 = m.P75
	v.P90 = m.P90
	v.P99 = m.P99
	return nil
}
