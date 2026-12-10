package types

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// OrderedObject preserves insertion order and unknown JSON fields.
type OrderedObject struct {
	Keys   []string
	Values map[string]json.RawMessage
}

func unknownOrderedFields(fields OrderedObject, known map[string]bool) OrderedObject {
	rest := NewOrderedObject()
	for _, key := range fields.Keys {
		if !known[key] {
			rest.Set(key, fields.Values[key])
		}
	}
	return rest
}

func NewOrderedObject() OrderedObject { return OrderedObject{Values: map[string]json.RawMessage{}} }
func (o *OrderedObject) Set(k string, v json.RawMessage) {
	if o.Values == nil {
		o.Values = map[string]json.RawMessage{}
	}
	if _, ok := o.Values[k]; !ok {
		o.Keys = append(o.Keys, k)
	}
	o.Values[k] = v
}
func (o OrderedObject) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	first := true
	seen := map[string]bool{}
	for _, k := range o.Keys {
		v, ok := o.Values[k]
		if !ok || seen[k] {
			continue
		}
		if !first {
			b.WriteByte(',')
		}
		first = false
		seen[k] = true
		key, _ := json.Marshal(k)
		b.Write(key)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func (o *OrderedObject) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	t, e := dec.Token()
	if e != nil {
		return e
	}
	if t != json.Delim('{') {
		return fmt.Errorf("expected object")
	}
	*o = NewOrderedObject()
	for dec.More() {
		k0, e := dec.Token()
		if e != nil {
			return e
		}
		k := k0.(string)
		var v json.RawMessage
		if e = dec.Decode(&v); e != nil {
			return e
		}
		o.Set(k, v)
	}
	_, e = dec.Token()
	return e
}
