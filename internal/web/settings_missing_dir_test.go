package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSettingsPutDoesNotCreateAgentDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	state := &appState{options: WebOptions{AgentDir: dir}}
	w := httptest.NewRecorder()
	state.settings(w, httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"theme":"dark"}`)))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body %q", w.Code, w.Body.String())
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("agent directory unexpectedly exists: %v", err)
	}
}
