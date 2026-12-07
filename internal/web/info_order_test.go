package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestInfoBootstrapWireFormat(t *testing.T) {
	s := &appState{options: WebOptions{Version: "1", Cwd: "/work<&>", AgentDir: "/agent", SocketPath: "/socket"}, scratch: "/scratch"}
	w := httptest.NewRecorder()
	s.info(w, httptest.NewRequest(http.MethodGet, "/api/info", nil))
	want := `{"version":"1","cwd":"/work<&>","agentDir":"/agent","socketPath":"/socket","exportDir":"/scratch/exports","uploadDir":"/scratch/uploads"}`
	if w.Code != http.StatusOK || w.Body.String() != want {
		t.Fatalf("status %d, body %q, want %q", w.Code, w.Body.String(), want)
	}
}
