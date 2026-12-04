package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestConstantTimeEqual(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{{"token", "token", true}, {"token", "other", false}, {"x", "xx", false}} {
		if got := constantTimeEqual(tc.a, tc.b); got != tc.want {
			t.Fatalf("constantTimeEqual(%q,%q)=%v", tc.a, tc.b, got)
		}
	}
}

func TestAuthGate(t *testing.T) {
	state := &appState{options: WebOptions{Token: "secret", AllowedHosts: []string{"127.0.0.1:9000"}}}
	called := false
	handler := state.auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true; w.WriteHeader(204) }))
	request := func(path string, headers map[string]string) *httptest.ResponseRecorder {
		called = false
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "127.0.0.1:9000"
		for k, v := range headers {
			if k == "Host" {
				req.Host = v
			} else {
				req.Header.Set(k, v)
			}
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	if got := request("/", map[string]string{"Host": "attacker"}); got.Code != 403 {
		t.Fatalf("host gate status=%d", got.Code)
	}
	if got := request("/", map[string]string{"Origin": "http://evil.invalid"}); got.Code != 403 {
		t.Fatalf("origin gate status=%d", got.Code)
	}
	if got := request("/", map[string]string{"Cookie": "other=x; bh_web_token=secret"}); got.Code != 204 || !called {
		t.Fatalf("cookie auth status=%d", got.Code)
	}
	if got := request("/", map[string]string{"Authorization": "Bearer secret"}); got.Code != 204 {
		t.Fatalf("bearer auth status=%d", got.Code)
	}
	if got := request("/?token=secret", nil); got.Code != http.StatusSeeOther || got.Header().Get("Set-Cookie") == "" {
		t.Fatalf("bootstrap status=%d headers=%v", got.Code, got.Header())
	}
	if got := request("/", nil); got.Code != 401 {
		t.Fatalf("missing token status=%d", got.Code)
	}
}
