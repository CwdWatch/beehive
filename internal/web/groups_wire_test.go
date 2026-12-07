package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGroupsWireFormat(t *testing.T) {
	s := &appState{options: WebOptions{AgentDir: t.TempDir()}}
	for _, tc := range []struct{ method, body, want string }{
		{http.MethodGet, "", `{}`},
		{http.MethodPut, `{"sessionId":"abc-1","label":"  Work<&>\u2028Next\u2029Line  "}`, "{\"abc-1\":\"Work<&>\u2028Next\u2029Line\"}"},
		{http.MethodGet, "", "{\"abc-1\":\"Work<&>\u2028Next\u2029Line\"}"},
	} {
		w := httptest.NewRecorder()
		s.groups(w, httptest.NewRequest(tc.method, "/api/groups", strings.NewReader(tc.body)))
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" || w.Body.String() != tc.want {
			t.Fatalf("%s: status %d, type %q, body %q; want 200 application/json %q", tc.method, w.Code, w.Header().Get("Content-Type"), w.Body.String(), tc.want)
		}
	}
}
