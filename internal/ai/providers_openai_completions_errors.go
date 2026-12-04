package ai

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

func OpenAISDKErrorMessage(status uint16, body string) string {
	var value any
	parsed := json.Unmarshal([]byte(body), &value) == nil && jsTruthy(value)
	var root any
	if parsed {
		root = value
	}
	var msg string
	if m, ok := root.(map[string]any); ok {
		if e, ok := m["error"]; ok && jsTruthy(e) {
			switch x := e.(type) {
			case map[string]any:
				if v, ok := x["message"]; ok && jsTruthy(v) {
					msg = jsString(v)
				} else {
					b, _ := json.Marshal(x)
					msg = string(b)
				}
			default:
				msg = jsString(e)
			}
		}
	} else if !parsed {
		msg = body
	}
	if msg != "" {
		return fmt.Sprintf("%d %s", status, msg)
	}
	return fmt.Sprintf("%d status code (no body)", status)
}
func jsTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	default:
		return true
	}
}
func jsString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	case map[string]any:
		return "[object Object]"
	case []any:
		a := make([]string, len(x))
		for i, v := range x {
			if v != nil {
				a[i] = jsString(v)
			}
		}
		return strings.Join(a, ",")
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}
