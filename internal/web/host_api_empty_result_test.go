package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

type emptyResultHost struct{ WebHost }

func (emptyResultHost) ProviderRows(context.Context, AuthMode) []ProviderRow { return nil }
func (emptyResultHost) HarnessEntries(string) ([]json.RawMessage, error)     { return nil, nil }

func TestHostEmptyResultEnvelopes(t *testing.T) {
	state := &appState{host: emptyResultHost{}}
	for _, tc := range []struct{ path, body string }{
		{"/api/auth/providers", "{\"providers\":[]}\n"},
		{"/api/harness", "{\"entries\":[]}\n"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			state.hostAPI(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if w.Code != http.StatusOK || w.Body.String() != tc.body {
				t.Fatalf("status %d body %q, want %q", w.Code, w.Body.String(), tc.body)
			}
		})
	}
}
