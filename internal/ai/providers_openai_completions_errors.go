package ai

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type openAICompletionHTTPError struct {
	Message           string
	Status            uint16
	Body              string
	Headers           map[string]string
	RequestID         *string
	SDKName           *string
	RetryAfterMS      *uint64
	ProviderErrorType *string
}

func (e *openAICompletionHTTPError) Error() string { return e.Message }

func openaiHTTPError(status uint16, body string, headers map[string]string) error {
	copiedHeaders := make(map[string]string, len(headers))
	for key, value := range headers {
		copiedHeaders[key] = value
	}
	return &openAICompletionHTTPError{
		Message: OpenAISDKErrorMessage(status, body),
		Status:  status,
		Body:    body,
		Headers: copiedHeaders,
	}
}

func openrouterRawMetadata(err error) *string {
	httpErr, ok := err.(*openAICompletionHTTPError)
	if !ok {
		return nil
	}
	var body any
	decoder := json.NewDecoder(strings.NewReader(httpErr.Body))
	if err := decoder.Decode(&body); err != nil {
		return nil
	}
	root, ok := body.(map[string]any)
	if !ok {
		return nil
	}
	apiError, ok := root["error"].(map[string]any)
	if !ok {
		return nil
	}
	metadata, ok := apiError["metadata"].(map[string]any)
	if !ok {
		return nil
	}
	raw, ok := metadata["raw"]
	if !ok || !jsTruthy(raw) {
		return nil
	}
	value := jsString(raw)
	return &value
}

func OpenAISDKErrorMessage(status uint16, body string) string {
	var parsed json.RawMessage
	if json.Unmarshal([]byte(body), &parsed) != nil || !jsonValueTruthy(parsed) {
		if body != "" {
			return fmt.Sprintf("%d %s", status, body)
		}
		return fmt.Sprintf("%d status code (no body)", status)
	}
	errorValue, ok := jsonObjectField(parsed, "error")
	if !ok || !jsonValueTruthy(errorValue) {
		return fmt.Sprintf("%d status code (no body)", status)
	}
	message, hasMessage := jsonObjectField(errorValue, "message")
	if hasMessage && jsonValueTruthy(message) {
		var text string
		if json.Unmarshal(message, &text) == nil {
			return fmt.Sprintf("%d %s", status, text)
		}
		return fmt.Sprintf("%d %s", status, compactJSON(message))
	}
	return fmt.Sprintf("%d %s", status, compactJSON(errorValue))
}

func jsonObjectField(raw json.RawMessage, name string) (json.RawMessage, bool) {
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil {
		return nil, false
	}
	value, ok := object[name]
	return value, ok
}

func jsonValueTruthy(raw json.RawMessage) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return false
	}
	return jsTruthy(value)
}

func compactJSON(raw json.RawMessage) string {
	var compact bytes.Buffer
	if json.Compact(&compact, raw) != nil {
		return string(raw)
	}
	return compact.String()
}

func jsTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		n, err := x.Float64()
		return err != nil || n != 0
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
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			return x.String()
		}
		return strconv.FormatFloat(f, 'f', -1, 64)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}
