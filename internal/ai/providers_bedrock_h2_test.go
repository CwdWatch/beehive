package ai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"
)

func TestBedrockH2PriorKnowledgeRequestAndBody(t *testing.T) {
	server := httptest.NewServer(h2c.NewHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			t.Errorf("protocol = %s", r.Proto)
		}
		if r.Method != "POST" || r.Header.Get("x-test") != "value" {
			t.Errorf("request = %s %v", r.Method, r.Header)
		}
		_, _ = w.Write([]byte("response body"))
	}), &http2.Server{}))
	defer server.Close()
	response, err := sendBedrockH2(H2RequestOptions{URL: server.URL, Headers: [][2]string{{"x-test", "value"}}, Body: []byte("request body"), Signal: context.Background()})
	if err != nil {
		t.Fatal(err)
	}
	defer response.Close()
	if response.Status != http.StatusOK {
		t.Fatalf("status = %d", response.Status)
	}
	body, err := response.ReadAllText()
	if err != nil {
		t.Fatal(err)
	}
	if body != "response body" {
		t.Fatalf("body = %q", body)
	}
}
func TestBedrockH2TransportSelection(t *testing.T) {
	if got := selectBedrockTransport("https", false, false); got != BedrockH2TLSALPN {
		t.Fatalf("https transport = %q", got)
	}
	if got := selectBedrockTransport("http", false, false); got != BedrockH2Cleartext {
		t.Fatalf("http transport = %q", got)
	}
	if got := selectBedrockTransport("https", false, true); got != BedrockHTTP1Handler {
		t.Fatalf("proxy transport = %q", got)
	}
	if got := selectBedrockTransport("https", true, false); got != BedrockHTTP1Handler {
		t.Fatalf("forced transport = %q", got)
	}
}
func TestBedrockH2ErrorClassification(t *testing.T) {
	err := classifyBedrockH2Error(&http2.StreamError{Code: http2.ErrCodeInternal}, "mid-body", "host:80")
	if err == nil || !strings.Contains(err.Error(), "NGHTTP2_INTERNAL_ERROR") {
		t.Fatalf("stream reset error = %v", err)
	}
}
