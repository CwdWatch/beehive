package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTranscribeRunsTheOperatorScriptOnTheRecording(t *testing.T) {
	dir := t.TempDir()
	s := &appState{options: WebOptions{AgentDir: dir}}
	call := func(method, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.transcribe(w, httptest.NewRequest(method, "/api/transcribe", strings.NewReader(body)))
		return w
	}
	if got := call(http.MethodGet, "").Body.String(); got != "{\"available\":false}\n" {
		t.Fatalf("without a script: %q", got)
	}
	script := "#!/bin/sh\nprintf 'heard: '; cat \"$1\"; echo\n"
	if err := os.WriteFile(filepath.Join(dir, "transcribe"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := call(http.MethodGet, "").Body.String(); got != "{\"available\":true}\n" {
		t.Fatalf("with a script: %q", got)
	}
	if got := call(http.MethodPost, "hello").Body.String(); got != "{\"text\":\"heard: hello\"}\n" {
		t.Fatalf("transcript: %q", got)
	}
}
