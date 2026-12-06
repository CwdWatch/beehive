package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestKeybindingsRejectsInvalidUTF8(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "keybindings.json"), []byte{'{', '"', 'x', '"', ':', '"', 0xff, '"', '}'}, 0600); err != nil {
		t.Fatal(err)
	}
	state := &appState{options: WebOptions{AgentDir: dir}}
	w := httptest.NewRecorder()
	state.keybindings(w, httptest.NewRequest(http.MethodGet, "/api/keybindings", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d; body %q", w.Code, http.StatusInternalServerError, w.Body.String())
	}
}
