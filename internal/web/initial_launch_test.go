package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestInitialLaunchRequiresAuthenticationAndCanOnlyBeClaimedOnce(t *testing.T) {
	const payload = `{"config":{"cwd":"/project"},"prompt":{"message":"fixture"}}`
	router := Router(WebOptions{Token: "fixture", AllowedHosts: []string{"example.com"}, InitialLaunch: json.RawMessage(payload)}, nil)
	for _, tc := range []struct {
		auth   string
		status int
	}{{"", http.StatusUnauthorized}, {"Bearer fixture", http.StatusOK}, {"Bearer fixture", http.StatusGone}} {
		req := httptest.NewRequest(http.MethodPost, "/api/initial-launch", nil)
		req.Header.Set("Authorization", tc.auth)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != tc.status || (out.Code == http.StatusOK && (out.Body.String() != payload+"\n" || out.Header().Get("Cache-Control") != "no-store")) {
			t.Fatalf("claim = %d %s, want status %d", out.Code, out.Body, tc.status)
		}
	}
}

// failedLaunchWriter simulates a client disconnect while the response is written.
type failedLaunchWriter struct{ header http.Header }

func (w *failedLaunchWriter) Header() http.Header       { return w.header }
func (w *failedLaunchWriter) WriteHeader(int)           {}
func (w *failedLaunchWriter) Write([]byte) (int, error) { return 0, errors.New("disconnected") }

func TestInitialLaunchRetriesAfterFailedResponseWrite(t *testing.T) {
	const payload = `{"config":{"cwd":"/project"},"prompt":null}`
	router := Router(WebOptions{Token: "fixture", AllowedHosts: []string{"example.com"}, InitialLaunch: json.RawMessage(payload)}, nil)
	request := func() *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/api/initial-launch", nil)
		req.Header.Set("Authorization", "Bearer fixture")
		return req
	}
	router.ServeHTTP(&failedLaunchWriter{header: make(http.Header)}, request())
	out := httptest.NewRecorder()
	router.ServeHTTP(out, request())
	if out.Code != http.StatusOK || out.Body.String() != payload+"\n" {
		t.Fatalf("retry = %d %s", out.Code, out.Body)
	}
	out = httptest.NewRecorder()
	router.ServeHTTP(out, request())
	if out.Code != http.StatusGone {
		t.Fatalf("after successful retry = %d", out.Code)
	}
}
