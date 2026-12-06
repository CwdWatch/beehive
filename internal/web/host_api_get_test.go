package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

type failingGetHost struct {
	WebHost
	called  bool
	session string
}

func (h *failingGetHost) HarnessEntries(string) ([]json.RawMessage, error) {
	return nil, errors.New("fixture error")
}
func (h *failingGetHost) GlobalModels() (json.RawMessage, error) {
	return nil, errors.New("fixture error")
}
func (h *failingGetHost) ChildPolicy(session string) (json.RawMessage, error) {
	h.called = true
	h.session = session
	return nil, errors.New("fixture error")
}

func TestHostGetErrorsAndChildPolicyQuery(t *testing.T) {
	for _, tc := range []struct {
		path    string
		status  int
		body    string
		called  bool
		session string
	}{
		{"/api/harness", 500, "fixture error", false, ""},
		{"/api/global-models", 500, "fixture error", false, ""},
		{"/api/child-policy", 400, "Failed to deserialize query string: missing field `sessionFile`", false, ""},
		{"/api/child-policy?sessionFile=a&sessionFile=b", 400, "Failed to deserialize query string: duplicate field `sessionFile`", false, ""},
		{"/api/child-policy?sessionFile=", 500, "fixture error", true, ""},
		{"/api/child-policy?sessionFile=a%3Bb", 500, "fixture error", true, "a;b"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			h := &failingGetHost{}
			w := httptest.NewRecorder()
			(&appState{host: h}).hostAPI(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if w.Code != tc.status || w.Body.String() != tc.body || h.called != tc.called || h.session != tc.session || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
				t.Fatalf("status=%d body=%q called=%v session=%q headers=%v", w.Code, w.Body.String(), h.called, h.session, w.Header())
			}
		})
	}
}
