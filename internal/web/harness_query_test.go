package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

type harnessQueryHost struct {
	WebHost
	session string
	called  bool
}

func (h *harnessQueryHost) HarnessEntries(session string) ([]json.RawMessage, error) {
	h.called = true
	h.session = session
	return []json.RawMessage{}, nil
}

func TestHarnessQueryMatchesAxum(t *testing.T) {
	for _, tc := range []struct {
		query         string
		status        int
		body, session string
		called        bool
	}{
		{"?sessionFile=a&sessionFile=b", 400, "Failed to deserialize query string: duplicate field `sessionFile`", "", false},
		{"?sessionFile=a;foo=b", 200, "{\"entries\":[]}\n", "a;foo=b", true},
		{"?sessionFile=%FF%FF", 200, "{\"entries\":[]}\n", "��", true},
	} {
		t.Run(tc.query, func(t *testing.T) {
			host := &harnessQueryHost{}
			state := &appState{host: host}
			w := httptest.NewRecorder()
			state.hostAPI(w, httptest.NewRequest(http.MethodGet, "/api/harness"+tc.query, nil))
			if w.Code != tc.status || w.Body.String() != tc.body || host.called != tc.called || host.session != tc.session {
				t.Fatalf("status=%d body=%q called=%v session=%q", w.Code, w.Body.String(), host.called, host.session)
			}
		})
	}
}
