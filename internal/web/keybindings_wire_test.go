package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestKeybindingsSerdeWire(t *testing.T) {
	dir := t.TempDir()
	input := `{"z":"first","a":{"y":"&","x":["<",1.0,"\u2028"]},"z":"last<&"}`
	if err := os.WriteFile(filepath.Join(dir, "keybindings.json"), []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	state := &appState{options: WebOptions{AgentDir: dir}}
	w := httptest.NewRecorder()
	state.keybindings(w, httptest.NewRequest(http.MethodGet, "/api/keybindings", nil))
	want := `{"z":"last<&","a":{"y":"&","x":["<",1.0," "]}}`
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" || w.Body.String() != want {
		t.Fatalf("status=%d content-type=%q body=%q; want %q", w.Code, w.Header().Get("Content-Type"), w.Body.String(), want)
	}
}
