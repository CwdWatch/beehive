package core

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOAuthRedirectURIsAndPortValidation(t *testing.T) {
	zero := uint16(0)
	if _, err := oauthRedirectURIs(&zero); err == nil {
		t.Fatal("zero callback port should fail")
	}
	uris, err := oauthRedirectURIs(nil)
	if err != nil || len(uris) != oauthCallbackCount || uris[0] != "http://localhost:53700/callback" || uris[len(uris)-1] != "http://localhost:53709/callback" {
		t.Fatalf("unexpected redirects: %v, %v", uris, err)
	}
}

func TestOAuthCallbackHandlerSettlesAndEscapesInput(t *testing.T) {
	server := &oauthCallbackServer{result: make(chan oauthCallbackResult, 1)}
	request := httptest.NewRequest("GET", "http://localhost/callback?code=c&state=s", nil)
	response := httptest.NewRecorder()
	server.handle(response, request)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "Beehive authentication completed") {
		t.Fatalf("unexpected success response: %d %s", response.Code, response.Body.String())
	}
	result := <-server.result
	if result.code == nil || result.code.Code != "c" || result.code.State != "s" {
		t.Fatalf("unexpected callback result: %#v", result.code)
	}

	server = &oauthCallbackServer{result: make(chan oauthCallbackResult, 1)}
	request = httptest.NewRequest("GET", "http://localhost/callback?error=%3Cscript%3E", nil)
	response = httptest.NewRecorder()
	server.handle(response, request)
	if response.Code != 400 || strings.Contains(response.Body.String(), "<script>") || !strings.Contains(response.Body.String(), "&lt;script&gt;") {
		t.Fatalf("unescaped callback error: %d %s", response.Code, response.Body.String())
	}
	if result = <-server.result; result.code != nil {
		t.Fatalf("error callback should settle without a code: %#v", result.code)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	if code, err := server.wait(ctx); err != context.DeadlineExceeded || code != nil {
		t.Fatalf("wait should honor cancellation, got %#v, %v", code, err)
	}
}
