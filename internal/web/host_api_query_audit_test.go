package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

type queryAuditHost struct {
	WebHost
	mode    AuthMode
	session string
	called  bool
}

func (h *queryAuditHost) ProviderRows(_ context.Context, mode AuthMode) []ProviderRow {
	h.called = true
	h.mode = mode
	return []ProviderRow{}
}

func (h *queryAuditHost) HarnessEntries(session string) ([]json.RawMessage, error) {
	h.called = true
	h.session = session
	return []json.RawMessage{}, nil
}

func TestHostGetQueryFixtures(t *testing.T) {
	for _, tc := range []struct {
		path    string
		status  int
		body    string
		called  bool
		mode    AuthMode
		session string
	}{
		{"/api/auth/providers", 200, "{\"providers\":[]}\n", true, AuthLogin, ""},
		{"/api/auth/providers?other=x&mode=logout", 200, "{\"providers\":[]}\n", true, AuthLogout, ""},
		{"/api/auth/providers?mode=", 400, "Failed to deserialize query string: unknown variant ``, expected `login` or `logout`", false, "", ""},
		{"/api/auth/providers?mode=login&mode=logout", 400, "Failed to deserialize query string: duplicate field `mode`", false, "", ""},
		{"/api/harness", 200, "{\"entries\":[]}\n", true, "", ""},
		{"/api/harness?sessionFile=a%2Fb+%FF&other=x", 200, "{\"entries\":[]}\n", true, "", "a/b �"},
		{"/api/harness?sessionFile=x&sessionFile=y", 400, "Failed to deserialize query string: duplicate field `sessionFile`", false, "", ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			h := &queryAuditHost{}
			w := httptest.NewRecorder()
			(&appState{host: h}).hostAPI(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if w.Code != tc.status || w.Body.String() != tc.body || h.called != tc.called || h.mode != tc.mode || h.session != tc.session {
				t.Fatalf("status=%d body=%q called=%v mode=%q session=%q", w.Code, w.Body.String(), h.called, h.mode, h.session)
			}
		})
	}
}
