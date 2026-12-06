package web

import (
	"encoding/json"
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
