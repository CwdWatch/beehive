package types

import (
	"encoding/json"
	"fmt"
	"reflect"
)

func encodeOrdered(fields []struct {
	k string
	v any
}, rest OrderedObject) ([]byte, error) {
	o := NewOrderedObject()
	for _, f := range fields {
		if f.v == nil {
			continue
		}
		value := reflect.ValueOf(f.v)
		if (value.Kind() == reflect.Ptr || value.Kind() == reflect.Map || value.Kind() == reflect.Slice || value.Kind() == reflect.Interface) && value.IsNil() {
			continue
		}
		b, e := json.Marshal(f.v)
		if e != nil {
			return nil, e
		}
		o.Set(f.k, b)
	}
	for _, k := range rest.Keys {
		if _, ok := o.Values[k]; !ok {
			o.Set(k, rest.Values[k])
		}
	}
	return json.Marshal(o)
}
func decodeFlat(b []byte, known map[string]any, rest *OrderedObject) error {
	var o OrderedObject
	if e := json.Unmarshal(b, &o); e != nil {
		return e
	}
	for k, v := range known {
		if raw, ok := o.Values[k]; ok {
			if e := json.Unmarshal(raw, v); e != nil {
				return e
			}
		}
	}
	*rest = NewOrderedObject()
	for _, k := range o.Keys {
		if _, ok := known[k]; !ok && k != "type" {
			rest.Set(k, o.Values[k])
		}
	}
	return nil
}
func (v TextContent) MarshalJSON() ([]byte, error) {
	return encodeOrdered([]struct {
		k string
		v any
	}{{"text", v.Text}, {"textSignature", v.TextSignature}}, v.Rest)
}
func (v *TextContent) UnmarshalJSON(b []byte) error {
	var x struct {
		Text          *string `json:"text"`
		TextSignature *string `json:"textSignature"`
	}
	if e := json.Unmarshal(b, &x); e != nil {
		return e
	}
	if x.Text == nil {
		return fmt.Errorf("text content missing text")
	}
	v.Text = *x.Text
	v.TextSignature = x.TextSignature
	return decodeFlat(b, map[string]any{"text": &v.Text, "textSignature": &v.TextSignature}, &v.Rest)
}
func (v ThinkingContent) MarshalJSON() ([]byte, error) {
	return encodeOrdered([]struct {
		k string
		v any
	}{{"thinking", v.Thinking}, {"thinkingSignature", v.ThinkingSignature}, {"redacted", v.Redacted}}, v.Rest)
}
func (v *ThinkingContent) UnmarshalJSON(b []byte) error {
	var x struct {
		Thinking  *string `json:"thinking"`
		Signature *string `json:"thinkingSignature"`
		Redacted  *bool   `json:"redacted"`
	}
	if e := json.Unmarshal(b, &x); e != nil {
		return e
	}
	if x.Thinking == nil {
		return fmt.Errorf("thinking content missing thinking")
	}
	v.Thinking = *x.Thinking
	v.ThinkingSignature = x.Signature
	v.Redacted = x.Redacted
	return decodeFlat(b, map[string]any{"thinking": &v.Thinking, "thinkingSignature": &v.ThinkingSignature, "redacted": &v.Redacted}, &v.Rest)
}
func (v ImageContent) MarshalJSON() ([]byte, error) {
	return encodeOrdered([]struct {
		k string
		v any
	}{{"data", v.Data}, {"mimeType", v.MimeType}}, v.Rest)
}
func (v *ImageContent) UnmarshalJSON(b []byte) error {
	var x struct {
		Data *string `json:"data"`
		Mime *string `json:"mimeType"`
	}
	if e := json.Unmarshal(b, &x); e != nil {
		return e
	}
	if x.Data == nil || x.Mime == nil {
		return fmt.Errorf("image content missing data or mimeType")
	}
	v.Data = *x.Data
	v.MimeType = *x.Mime
	return decodeFlat(b, map[string]any{"data": &v.Data, "mimeType": &v.MimeType}, &v.Rest)
}
func (v ToolCall) MarshalJSON() ([]byte, error) {
	return encodeOrdered([]struct {
		k string
		v any
	}{{"id", v.ID}, {"name", v.Name}, {"arguments", v.Arguments}, {"thoughtSignature", v.ThoughtSignature}}, v.Rest)
}
func (v *ToolCall) UnmarshalJSON(b []byte) error {
	var x struct {
		ID        *string        `json:"id"`
		Name      *string        `json:"name"`
		Arguments *OrderedObject `json:"arguments"`
		Signature *string        `json:"thoughtSignature"`
	}
	if e := json.Unmarshal(b, &x); e != nil {
		return e
	}
	if x.ID == nil || x.Name == nil || x.Arguments == nil {
		return fmt.Errorf("tool call missing id, name, or arguments")
	}
	v.ID = *x.ID
	v.Name = *x.Name
	v.Arguments = *x.Arguments
	v.ThoughtSignature = x.Signature
	return decodeFlat(b, map[string]any{"id": &v.ID, "name": &v.Name, "arguments": &v.Arguments, "thoughtSignature": &v.ThoughtSignature}, &v.Rest)
}
