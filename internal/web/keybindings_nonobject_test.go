package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestKeybindingsRejectsNonObjectJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keybindings.json")
	state := &appState{options: WebOptions{AgentDir: dir}}
	for _, input := range []string{"[]", "42", `"text"`, "null"} {
		t.Run(input, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(input), 0600); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			state.keybindings(w, httptest.NewRequest(http.MethodGet, "/api/keybindings", nil))
			if w.Code != http.StatusInternalServerError || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Body.String() != path+" is not a JSON object" {
				t.Fatalf("status %d, headers %v, body %q", w.Code, w.Header(), w.Body.String())
			}
		})
	}
}
