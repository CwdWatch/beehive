package agent

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

func ValidateToolArguments(toolName string, schema map[string]any, arguments any) (any, error) {
	args := coerceValue(schema, arguments)
	errs := []string{}
	checkValue(schema, args, "root", &errs)
	if len(errs) == 0 {
		return args, nil
	}
	b, _ := json.MarshalIndent(arguments, "", "  ")
	lines := make([]string, len(errs))
	for i, e := range errs {
		lines[i] = "  - " + e
	}
	return nil, fmt.Errorf("Validation failed for tool %q:\n%s\n\nReceived arguments:\n%s", toolName, strings.Join(lines, "\n"), b)
}
func coerceValue(s map[string]any, v any) any {
	ty, _ := s["type"].(string)
	switch x := v.(type) {
	case string:
		switch ty {
		case "number":
			if n, e := strconv.ParseFloat(strings.TrimSpace(x), 64); e == nil {
				return n
			}
		case "integer":
			if n, e := strconv.ParseInt(strings.TrimSpace(x), 10, 64); e == nil {
				return n
			}
		case "boolean":
			if strings.EqualFold(strings.TrimSpace(x), "true") {
				return true
			}
			if strings.EqualFold(strings.TrimSpace(x), "false") {
				return false
			}
		}
	case float64:
		if ty == "string" {
			return strconv.FormatFloat(x, 'f', -1, 64)
		}
	case bool:
		if ty == "string" {
			return strconv.FormatBool(x)
		}
	case map[string]any:
		if props, ok := s["properties"].(map[string]any); ok {
			for k, val := range x {
				if sub, ok := props[k].(map[string]any); ok {
					x[k] = coerceValue(sub, val)
				}
			}
		}
	}
	return v
}
func checkValue(s map[string]any, v any, path string, errs *[]string) {
	if t, ok := s["type"].(string); ok && !typeMatches(t, v) {
		*errs = append(*errs, path+": Expected "+t+", received "+typeName(v))
		return
	}
	if e, ok := s["enum"].([]any); ok {
		found := false
		for _, x := range e {
			if fmt.Sprint(x) == fmt.Sprint(v) {
				found = true
			}
		}
		if !found {
			*errs = append(*errs, path+": Value did not match any of the expected enum values")
		}
	}
	switch x := v.(type) {
	case map[string]any:
		props, _ := s["properties"].(map[string]any)
		for k, raw := range props {
			if sub, ok := raw.(map[string]any); ok {
				if val, exists := x[k]; exists {
					checkValue(sub, val, path+"."+k, errs)
				}
			}
		}
		if req, ok := s["required"].([]any); ok {
			for _, r := range req {
				if k, ok := r.(string); ok {
					if _, exists := x[k]; !exists {
						*errs = append(*errs, path+": Required property '"+k+"' is missing")
					}
				}
			}
		}
	case []any:
		if item, ok := s["items"].(map[string]any); ok {
			for i, val := range x {
				checkValue(item, val, fmt.Sprintf("%s[%d]", path, i), errs)
			}
		}
	}
}
func typeMatches(t string, v any) bool {
	switch t {
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "number":
		switch v.(type) {
		case float64, int, int64, json.Number:
			return true
		}
	case "integer":
		n, ok := v.(float64)
		return ok && n == float64(int64(n))
	case "null":
		return v == nil
	}
	return true
}
func typeName(v any) string {
	switch v.(type) {
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case bool:
		return "boolean"
	case float64, int, int64:
		return "number"
	case nil:
		return "null"
	default:
		return "unknown"
	}
}
