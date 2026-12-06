package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestGroupsReadErrorsReturnOSMessage(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		setup      func(string) error
	}{
		{"groups path is a file", "Not a directory (os error 20)", func(dir string) error { return os.WriteFile(filepath.Join(dir, "agents-view-groups"), nil, 0600) }},
		{"group entry is a directory", "Is a directory (os error 21)", func(dir string) error { return os.MkdirAll(filepath.Join(dir, "agents-view-groups", "session"), 0700) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := tc.setup(dir); err != nil {
				t.Fatal(err)
			}
			s := &appState{options: WebOptions{AgentDir: dir}}
			w := httptest.NewRecorder()
			s.groups(w, httptest.NewRequest(http.MethodGet, "/api/groups", nil))
			if w.Code != http.StatusInternalServerError || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Body.String() != tc.want {
				t.Fatalf("status %d, headers %v, body %q; want %q", w.Code, w.Header(), w.Body.String(), tc.want)
			}
		})
	}
}
