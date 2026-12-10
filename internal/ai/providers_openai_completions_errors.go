package ai

import (
	"bytes"
	"encoding/json"
	"fmt"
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
