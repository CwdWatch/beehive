package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestDownloadMetadataAndBytes(t *testing.T) {
	dir := t.TempDir()
	exports := filepath.Join(dir, "exports")
	if err := os.Mkdir(exports, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(exports, `report".bin`), []byte{0, 1, 255}, 0600); err != nil {
		t.Fatal(err)
	}
	s := &appState{scratch: dir}
	w := httptest.NewRecorder()
	s.download(w, httptest.NewRequest(http.MethodGet, "/api/download/report%22.bin", nil))
	if w.Code != http.StatusOK || w.Header().Get("Content-Disposition") != `attachment; filename="report.bin"` || w.Header().Get("Content-Type") != "application/octet-stream" || string(w.Body.Bytes()) != string([]byte{0, 1, 255}) {
		t.Fatalf("status %d, headers %v, body %v", w.Code, w.Header(), w.Body.Bytes())
	}
}

func TestDownloadInvalidFileName(t *testing.T) {
	s := &appState{scratch: t.TempDir()}
	w := httptest.NewRecorder()
	s.download(w, httptest.NewRequest(http.MethodGet, "/api/download/..", nil))
	if w.Code != http.StatusBadRequest || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Body.String() != "invalid file name" {
		t.Fatalf("status %d, headers %v, body %q", w.Code, w.Header(), w.Body.String())
	}
}
