package agent

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

type validationIssue struct{ path, message string }

// ValidateToolArguments applies the JSON Schema subset used by tool definitions, including TypeBox-style primitive conversion.
func ValidateToolArguments(toolName string, schema any, arguments any) (any, error) {
	args := coerceValue(schema, arguments)
	issues := make([]validationIssue, 0)
	checkValue(schema, args, "", &issues)
	if len(issues) == 0 {
		return args, nil
	}
	lines := make([]string, len(issues))
	for i, issue := range issues {
		path := issue.path
		if path == "" {
			path = "root"
		}
		lines[i] = "  - " + path + ": " + issue.message
	}
	received, err := json.MarshalIndent(arguments, "", "  ")
	if err != nil {
		received = []byte(fmt.Sprint(arguments))
	}
	return nil, fmt.Errorf("Validation failed for tool %q:\n%s\n\nReceived arguments:\n%s", toolName, strings.Join(lines, "\n"), received)
}

func schemaMap(schema any) map[string]any {
	switch s := schema.(type) {
	case map[string]any:
		return s
	default:
		return nil
	}
}
func schemaType(schema any) []string {
	s := schemaMap(schema)
	if s == nil {
		return nil
	}
	switch v := s["type"].(type) {
	case string:
		return []string{v}
	case []any:
		types := make([]string, 0, len(v))
		for _, item := range v {
			if t, ok := item.(string); ok {
				types = append(types, t)
			}
		}
		return types
	case []string:
		return v
	}
	return nil
}
func coerceValue(schema, value any) any {
	s := schemaMap(schema)
	types := schemaType(schema)
	if len(types) == 0 {
		return coerceChildren(s, value)
	}
	for _, target := range types {
		switch v := value.(type) {
		case string:
			switch target {
			case "number":
				if n, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
					return coerceChildren(s, numberValue(n))
				}
			case "integer":
				if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
					return coerceChildren(s, n)
				}
			case "boolean":
				switch strings.ToLower(strings.TrimSpace(v)) {
				case "true":
					return coerceChildren(s, true)
				case "false":
					return coerceChildren(s, false)
				}
			}
		case json.Number:
			switch target {
			case "string":
				return coerceChildren(s, v.String())
			}
		case float64:
			if target == "string" {
				return coerceChildren(s, strconv.FormatFloat(v, 'g', -1, 64))
			}
		case float32:
			if target == "string" {
				return coerceChildren(s, strconv.FormatFloat(float64(v), 'g', -1, 32))
			}
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
			if target == "string" {
				return coerceChildren(s, fmt.Sprint(v))
			}
		case bool:
			if target == "string" {
				return coerceChildren(s, strconv.FormatBool(v))
			}
		}
	}
	return coerceChildren(s, value)
}
func coerceChildren(schema map[string]any, value any) any {
	if schema == nil {
		return value
	}
	switch v := value.(type) {
	case map[string]any:
		properties := schemaMap(schema["properties"])
		for key, sub := range properties {
			if child, ok := v[key]; ok {
				v[key] = coerceValue(sub, child)
			}
		}
		if extra := schemaMap(schema["additionalProperties"]); extra != nil {
			for key, child := range v {
				if _, known := properties[key]; !known {
					v[key] = coerceValue(extra, child)
				}
			}
		}
	case []any:
		if tuple, ok := schema["items"].([]any); ok {
			for i, item := range v {
				if i < len(tuple) {
					v[i] = coerceValue(tuple[i], item)
				}
			}
		} else if itemSchema, ok := schema["items"]; ok {
			for i, item := range v {
				v[i] = coerceValue(itemSchema, item)
			}
		}
	}
	return value
}
func numberValue(n float64) any {
	if !math.IsNaN(n) && !math.IsInf(n, 0) && math.Trunc(n) == n && math.Abs(n) < 9007199254740992 {
		return int64(n)
	}
	return n
}
func checkValue(schema, value any, path string, issues *[]validationIssue) {
	s := schemaMap(schema)
	types := schemaType(schema)
	if len(types) > 0 {
		matches := false
		for _, t := range types {
			if typeMatches(t, value) {
				matches = true
				break
			}
		}
		if !matches {
			*issues = append(*issues, validationIssue{path, "Expected " + strings.Join(types, "/") + ", received " + typeName(value)})
			return
		}
	}
	if enum, ok := s["enum"].([]any); ok {
		found := false
		for _, allowed := range enum {
			if reflect.DeepEqual(allowed, value) {
				found = true
				break
			}
		}
		if !found {
			*issues = append(*issues, validationIssue{path, "Value did not match any of the expected enum values"})
		}
	} else if enum, ok := s["enum"].([]string); ok {
		found := false
		for _, allowed := range enum {
			if allowed == value {
				found = true
				break
			}
		}
		if !found {
			*issues = append(*issues, validationIssue{path, "Value did not match any of the expected enum values"})
		}
	}
	if expected, ok := s["const"]; ok && !reflect.DeepEqual(expected, value) {
		*issues = append(*issues, validationIssue{path, "Value did not match the expected const value"})
	}
	switch v := value.(type) {
	case map[string]any:
		if hasType(types, "object") || s["properties"] != nil {
			properties := schemaMap(s["properties"])
			keys := make([]string, 0, len(properties))
			for key := range properties {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				if child, ok := v[key]; ok {
					checkValue(properties[key], child, joinPath(path, key), issues)
				}
			}
			if required, ok := s["required"].([]any); ok {
				for _, raw := range required {
					if key, ok := raw.(string); ok {
						if _, exists := v[key]; !exists {
							*issues = append(*issues, validationIssue{path, fmt.Sprintf("Required property '%s' is missing", key)})
						}
					}
				}
			} else if required, ok := s["required"].([]string); ok {
				for _, key := range required {
					if _, exists := v[key]; !exists {
						*issues = append(*issues, validationIssue{path, fmt.Sprintf("Required property '%s' is missing", key)})
					}
				}
			}
			if additional, ok := s["additionalProperties"].(bool); ok && !additional && s["properties"] != nil {
				keys = keys[:0]
				for key := range v {
					if _, known := properties[key]; !known {
						keys = append(keys, key)
					}
				}
				sort.Strings(keys)
				for _, key := range keys {
					*issues = append(*issues, validationIssue{joinPath(path, key), "Property is not allowed by additionalProperties"})
				}
			}
		}
	case []any:
		if tuple, ok := s["items"].([]any); ok {
			for i, item := range v {
				if i < len(tuple) {
					checkValue(tuple[i], item, joinPath(path, strconv.Itoa(i)), issues)
				}
			}
		} else if itemSchema, ok := s["items"]; ok {
			for i, item := range v {
				checkValue(itemSchema, item, joinPath(path, strconv.Itoa(i)), issues)
			}
		}
	default:
		if number, ok := numberAsFloat(v); ok {
			if minimum, exists := numberAsFloat(s["minimum"]); exists && number < minimum {
				*issues = append(*issues, validationIssue{path, fmt.Sprintf("Expected value to be greater than or equal to %v", minimum)})
			}
			if maximum, exists := numberAsFloat(s["maximum"]); exists && number > maximum {
				*issues = append(*issues, validationIssue{path, fmt.Sprintf("Expected value to be less than or equal to %v", maximum)})
			}
		}
	}
}
func hasType(types []string, want string) bool {
	for _, t := range types {
		if t == want {
			return true
		}
	}
	return false
}
func joinPath(path, part string) string {
	if path == "" {
		return part
	}
	return path + "." + part
}
func numberAsFloat(value any) (float64, bool) {
	switch n := value.(type) {
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int8:
		return float64(n), true
	case int16:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint8:
		return float64(n), true
	case uint16:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
	}
	return 0, false
}
func typeMatches(typ string, value any) bool {
	switch typ {
	case "null":
		return value == nil
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "integer":
		n, ok := numberAsFloat(value)
		return ok && math.Trunc(n) == n
	case "number":
		_, ok := numberAsFloat(value)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "object":
		_, ok := value.(map[string]any)
		return ok
	default:
		return true
	}
}
func typeName(value any) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	case json.Number:
		if _, err := v.Int64(); err == nil {
			return "integer"
		}
		if _, err := strconv.ParseUint(v.String(), 10, 64); err == nil {
			return "integer"
		}
		return "number"
	case float64:
		if math.Trunc(v) == v && math.Abs(v) < 9007199254740992 {
			return "integer"
		}
		return "number"
	default:
		if _, ok := numberAsFloat(value); ok {
			return "integer"
		}
		return "unknown"
	}
}
