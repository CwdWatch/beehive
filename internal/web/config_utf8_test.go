package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestConfigGetRejectsInvalidUTF8(t *testing.T) {
	dir := t.TempDir()
	d, err := db.OpenHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.Exec(`INSERT INTO agent_view_groups(session_id,label) VALUES(?,?)`, "session-1", string([]byte{0xff})); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"settings.json", "keybindings.json"} {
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
