package daemon

import "fmt"

// ValidateInitialize enforces the ACP initialize protocolVersion number field.
func ValidateInitialize(id any, params map[string]any) (map[string]any, bool) {
	value, ok := params["protocolVersion"]
	if ok {
		switch value.(type) {
		case float64, float32, int, int64, uint64:
			return nil, true
		}
	}
	received := "undefined"
	if ok {
		switch value.(type) {
		case string:
			received = "string"
		case bool:
			received = "boolean"
		case nil:
			received = "null"
		case map[string]any, []any:
			received = "object"
		default:
			return nil, true
		}
	}
	data := map[string]any{"_errors": []any{}, "protocolVersion": map[string]any{"_errors": []string{fmt.Sprintf("Invalid input: expected number, received %s", received)}}}
	return ErrorResponse(id, INVALID_PARAMS, "Invalid params", data), false
}
