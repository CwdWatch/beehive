package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type providerQueryHost struct {
	WebHost
	mode AuthMode
}

func (h *providerQueryHost) ProviderRows(_ context.Context, mode AuthMode) []ProviderRow {
	h.mode = mode
	return []ProviderRow{}
}

func TestProvidersQueryMatchesRust(t *testing.T) {
	for _, tc := range []struct {
		query  string
		status int
		body   string
		mode   AuthMode
	}{
		{"", 200, `{"providers":[]}`, AuthLogin},
		{"?mode=logout", 200, `{"providers":[]}`, AuthLogout},
		{"?mode=", 400, "Failed to deserialize query string: unknown variant ``, expected `login` or `logout`", ""},
		{"?mode=%GG", 400, "Failed to deserialize query string: unknown variant `%GG`, expected `login` or `logout`", ""},
		{"?mode=login;mode=logout", 400, "Failed to deserialize query string: unknown variant `login;mode=logout`, expected `login` or `logout`", ""},
		{"?mode=login&mode=logout", 400, "Failed to deserialize query string: duplicate field `mode`", ""},
	} {
		t.Run(tc.query, func(t *testing.T) {
			host := &providerQueryHost{}
			state := &appState{host: host}
			w := httptest.NewRecorder()
			state.hostAPI(w, httptest.NewRequest(http.MethodGet, "/api/auth/providers"+tc.query, nil))
			body := w.Body.String()
			if tc.status == 200 {
				body = strings.TrimSuffix(body, "\n")
			}
			if w.Code != tc.status || body != tc.body || host.mode != tc.mode {
				t.Fatalf("status=%d body=%q mode=%q", w.Code, w.Body.String(), host.mode)
			}
		})
	}
}
