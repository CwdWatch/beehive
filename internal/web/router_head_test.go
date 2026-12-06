package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHeadInfoMatchesGetWithoutBody(t *testing.T) {
	router := Router(WebOptions{Version: "fixture", AllowedHosts: []string{"example.com"}}, nil)
	get := httptest.NewRecorder()
	getReq := httptest.NewRequest(http.MethodGet, "/api/info", nil)
	getReq.Header.Set("Authorization", "Bearer ")
	router.ServeHTTP(get, getReq)
	head := httptest.NewRecorder()
	headReq := httptest.NewRequest(http.MethodHead, "/api/info", nil)
	headReq.Header.Set("Authorization", "Bearer ")
	router.ServeHTTP(head, headReq)
	if get.Code != http.StatusOK || head.Code != get.Code || head.Header().Get("Content-Type") != get.Header().Get("Content-Type") || head.Body.Len() != 0 {
		t.Fatalf("GET: status %d headers %v; HEAD: status %d headers %v body %q", get.Code, get.Header(), head.Code, head.Header(), head.Body.String())
	}
}
