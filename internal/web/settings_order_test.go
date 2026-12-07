package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSettingsPutRetainsObjectOrder(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"z":{"later":1,"earlier":2},"a":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	state := &appState{options: WebOptions{AgentDir: dir}}
	w := httptest.NewRecorder()
	state.settings(w, httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"new":3}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"z\": {\n    \"later\": 1,\n    \"earlier\": 2\n  },\n  \"a\": true,\n  \"new\": 3\n}"
	if string(got) != want {
		t.Fatalf("settings = %s, want %s", got, want)
	}
}
