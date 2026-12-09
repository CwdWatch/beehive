package ai

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAnthropicRefusalIsNotRetryable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"refusal\"}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	}))
	defer server.Close()
	key := "test"
	out := streamAnthropic(Model{ID: "m", Provider: "anthropic", BaseURL: server.URL}, Context{}, &AnthropicOptions{Base: StreamOptions{APIKey: &key}}).Result()
	if out == nil {
		t.Fatal("no result")
	}
	for _, d := range out.Diagnostics {
		if d.Type == "provider_stream_failure" && string(d.Details.Values["kind"]) == `"refusal"` {
			return
		}
	}
	t.Fatalf("refusal not classified: %#v", out)
}
