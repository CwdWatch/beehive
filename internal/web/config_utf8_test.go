package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestConfigGetRejectsInvalidUTF8(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "agents-view-groups"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"settings.json", "keybindings.json", "agents-view-groups/session-1"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte{0xff}, 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := &appState{options: WebOptions{AgentDir: dir}}
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"settings", s.settings}, {"keybindings", s.keybindings}, {"groups", s.groups},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			tc.handler(w, httptest.NewRequest(http.MethodGet, "/", nil))
			if w.Code != http.StatusInternalServerError || w.Body.String() != "stream did not contain valid UTF-8" || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
				t.Fatalf("status %d, headers %v, body %q", w.Code, w.Header(), w.Body.String())
			}
		})
	}
}
