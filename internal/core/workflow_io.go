package core

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"reflect"
	"strconv"
	"strings"
)

type FieldType string

const (
	FieldString  FieldType = "string"
	FieldNumber  FieldType = "number"
	FieldInteger FieldType = "integer"
	FieldBoolean FieldType = "boolean"
	FieldArray   FieldType = "array"
	FieldObject  FieldType = "object"
	FieldNull    FieldType = "null"
)

type Field struct {
	Kind        FieldType `json:"type"`
	Required    bool      `json:"required"`
	Description *string   `json:"description,omitempty"`
	Choices     []any     `json:"choices,omitzero"`
}

func (f *Field) UnmarshalJSON(data []byte) error {
	var raw struct {
		Kind        *FieldType `json:"type"`
		Required    *bool      `json:"required"`
		Description *string    `json:"description"`
		Choices     []any      `json:"choices"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(&raw); err != nil {
		return err
	}
	if raw.Kind == nil || raw.Required == nil {
		return fmt.Errorf("workflow field requires type and required")
	}
	switch *raw.Kind {
	case FieldString, FieldNumber, FieldInteger, FieldBoolean, FieldArray, FieldObject, FieldNull:
	default:
		return fmt.Errorf("invalid workflow field type %q", *raw.Kind)
	}
	*f = Field{Kind: *raw.Kind, Required: *raw.Required, Description: raw.Description, Choices: raw.Choices}
	return nil
}

type Fields map[string]Field
type WorkflowInput struct {
	Data          map[string]any `json:"data"`
	OutputFields  Fields         `json:"outputFields"`
	ParentContext any            `json:"parentContext,omitempty"`
	HarnessMemory any            `json:"harnessMemory,omitempty"`
}

func valueMatchesType(kind FieldType, v any) bool {
	switch kind {
	case FieldString:
		_, ok := v.(string)
		return ok
	case FieldBoolean:
		_, ok := v.(bool)
		return ok
	case FieldNull:
		return v == nil
	case FieldArray:
		_, ok := v.([]any)
		return ok
	case FieldObject:
		_, ok := v.(map[string]any)
		return ok
	case FieldNumber:
		switch n := v.(type) {
		case json.Number:
			_, e := n.Float64()
			return e == nil
		case float64:
			return !math.IsNaN(n) && !math.IsInf(n, 0)
		case int, int64, uint64:
			return true
		}
	case FieldInteger:
		switch n := v.(type) {
		case json.Number:
			if n == "-0" {
				return false
			}
			if _, err := n.Int64(); err == nil {
				return true
			}
			_, err := strconv.ParseUint(string(n), 10, 64)
			return err == nil
		case int, int64, uint64:
			return true
		}
	}
	return false
}
func validateWorkflowNumbers(value any) error {
	switch value := value.(type) {
	case json.Number:
		if _, err := value.Float64(); err != nil {
			return fmt.Errorf("invalid JSON number %q: %w", value, err)
		}
	case []any:
		for _, item := range value {
			if err := validateWorkflowNumbers(item); err != nil {
				return err
			}
		}
	case map[string]any:
		for _, item := range value {
			if err := validateWorkflowNumbers(item); err != nil {
				return err
			}
		}
	}
	return nil
}

// workflowComparableValue keeps integer and floating-point JSON numbers distinct,
// while comparing different spellings of the same floating-point value equally.
func workflowComparableValue(value any) any {
	type number struct {
		kind byte
		i    int64
		u    uint64
		f    float64
	}
	switch value := value.(type) {
	case json.Number:
		if value != "-0" && !strings.ContainsAny(string(value), ".eE") {
			if i, err := value.Int64(); err == nil {
				if i < 0 {
					return number{kind: 'i', i: i}
				}
				return number{kind: 'u', u: uint64(i)}
			}
			if u, err := strconv.ParseUint(string(value), 10, 64); err == nil {
				return number{kind: 'u', u: u}
			}
		}
		f, _ := value.Float64()
		return number{kind: 'f', f: f}
	case float64:
		return number{kind: 'f', f: value}
	case int:
		return workflowComparableValue(json.Number(strconv.FormatInt(int64(value), 10)))
	case int64:
		return workflowComparableValue(json.Number(strconv.FormatInt(value, 10)))
	case uint64:
		return number{kind: 'u', u: value}
	case []any:
		result := make([]any, len(value))
		for i, item := range value {
			result[i] = workflowComparableValue(item)
		}
		return result
	case map[string]any:
		result := make(map[string]any, len(value))
		for key, item := range value {
			result[key] = workflowComparableValue(item)
		}
		return result
	default:
		return value
	}
}

func ValidateFields(side string, fields Fields, obj map[string]any) error {
	if err := validateWorkflowNumbers(obj); err != nil {
		return fmt.Errorf("workflow %s contains %w", side, err)
	}
	for key, f := range fields {
		v, ok := obj[key]
		if !ok {
			if f.Required {
				return fmt.Errorf("workflow %s is missing required field %q", side, key)
			}
			continue
		}
		if !valueMatchesType(f.Kind, v) {
			return fmt.Errorf("workflow %s field %q has the wrong type (expected %s)", side, key, f.Kind)
		}
		if f.Choices != nil {
			found := false
			for _, choice := range f.Choices {
				if reflect.DeepEqual(workflowComparableValue(choice), workflowComparableValue(v)) {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("workflow %s field %q is not one of its declared choices", side, key)
			}
		}
	}
	for key := range obj {
		if _, ok := fields[key]; !ok {
			return fmt.Errorf("workflow %s contains undeclared field %q", side, key)
		}
	}
	return nil
}
func ParseWorkflowInput(input any, inputFields, outputFields Fields) (WorkflowInput, error) {
	data, ok := input.(map[string]any)
	if !ok {
		return WorkflowInput{}, fmt.Errorf("workflow input must be a JSON object")
	}
	if err := ValidateFields("input", inputFields, data); err != nil {
		return WorkflowInput{}, err
	}
	return WorkflowInput{Data: data, OutputFields: outputFields}, nil
}

func ParseWorkflowOutput(fields Fields, text string) (any, error) {
	var v any
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return nil, fmt.Errorf("workflow final answer is not JSON: %w", err)
	}
	var extra any
	if err := d.Decode(&extra); err == nil {
		return nil, fmt.Errorf("workflow final answer is not JSON: trailing value")
	} else if err != io.EOF {
		return nil, fmt.Errorf("workflow final answer is not JSON: %w", err)
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("workflow output must be a JSON object")
	}
	if err := ValidateFields("output", fields, m); err != nil {
		return nil, err
	}
	return m, nil
}
