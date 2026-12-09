package ai

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAnthropicHTTPFailureClassified(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"invalid model"}}`))
	}))
	defer server.Close()
	key := "test"
	output := streamAnthropic(Model{ID: "m", Provider: "anthropic", BaseURL: server.URL}, Context{}, &AnthropicOptions{Base: StreamOptions{APIKey: &key}}).Result()
	if output == nil {
		t.Fatal("no result")
	}
	for _, d := range output.Diagnostics {
		if d.Type == "provider_stream_failure" {
			if string(d.Details.Values["kind"]) == `"invalid_request"` {
				return
			}
		}
	}
	t.Fatalf("HTTP 400 was not classified: %#v", output.Diagnostics)
}
