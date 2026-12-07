package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type policyUpdateHost struct {
	WebHost
	models FieldUpdate[[]string]
	effort FieldUpdate[string]
}

func (h *policyUpdateHost) SetChildPolicy(_ string, m FieldUpdate[[]string], e FieldUpdate[string]) error {
	h.models, h.effort = m, e
	return nil
}
func (h *policyUpdateHost) ChildPolicy(string) (json.RawMessage, error) {
	return json.RawMessage(`{"models":null,"effort":"high"}`), nil
}
func (h *policyUpdateHost) SetGlobalModels([]string) error { return nil }
func (h *policyUpdateHost) GlobalModels() (json.RawMessage, error) {
	return json.RawMessage(`{"models":["example"]}`), nil
}

func TestHostPolicyAndModelsUpdateResponses(t *testing.T) {
	h := &policyUpdateHost{}
	for _, tc := range []struct{ path, body, want string }{
		{"/api/child-policy", `{"sessionFile":"example","models":null,"effort":"high"}`, `{"models":null,"effort":"high"}`},
		{"/api/global-models", `{"models":["example"]}`, `{"models":["example"]}`},
	} {
		w := httptest.NewRecorder()
		(&appState{host: h}).hostAPI(w, httptest.NewRequest(http.MethodPut, tc.path, strings.NewReader(tc.body)))
		if w.Code != http.StatusOK || w.Body.String() != tc.want {
			t.Errorf("%s: status %d body %q", tc.path, w.Code, w.Body.String())
		}
	}
	if !h.models.Clear || !h.effort.Set || h.effort.Value != "high" {
		t.Errorf("updates: models=%+v effort=%+v", h.models, h.effort)
	}
}
