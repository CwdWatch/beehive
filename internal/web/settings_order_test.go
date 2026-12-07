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
	r := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"new":3}`))
	r.Header.Set("Content-Type", "application/json")
	state.settings(w, r)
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

func TestSettingsSerdeValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"remove":1,"retained":{"n":1e0,"text":"<>&\u2028"},"last":-0}`), 0600); err != nil {
		t.Fatal(err)
	}
	state := &appState{options: WebOptions{AgentDir: dir}}
	get := httptest.NewRecorder()
	state.settings(get, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	wantGet := "{\"remove\":1,\"retained\":{\"n\":1.0,\"text\":\"<>&\u2028\"},\"last\":-0.0}"
	if get.Code != http.StatusOK || get.Body.String() != wantGet {
		t.Fatalf("GET = %d %q, want %q", get.Code, get.Body.String(), wantGet)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"remove":null,"new":1e-7}`))
	r.Header.Set("Content-Type", "application/json")
	state.settings(w, r)
	want := "{\n  \"last\": -0.0,\n  \"retained\": {\n    \"n\": 1.0,\n    \"text\": \"<>& \"\n  },\n  \"new\": 1e-7\n}"
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("disk = %s, want %s", got, want)
	}
	wantResponse := "{\"last\":-0.0,\"retained\":{\"n\":1.0,\"text\":\"<>& \"},\"new\":1e-7}"
	if w.Code != http.StatusOK || w.Body.String() != wantResponse {
		t.Fatalf("response = %d %q, want %q", w.Code, w.Body.String(), wantResponse)
	}
}

func TestSettingsRejectsOverflowHiddenByDuplicateKey(t *testing.T) {
	const invalid = `{"value":1e400,"value":1}`
	for _, tc := range []struct {
		name   string
		method string
		stored string
		body   string
		status int
	}{
		{"get stored", http.MethodGet, invalid, "", http.StatusInternalServerError},
		{"put stored", http.MethodPut, invalid, `{}`, http.StatusInternalServerError},
		{"put patch", http.MethodPut, `{}`, invalid, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			if err := os.WriteFile(path, []byte(tc.stored), 0600); err != nil {
				t.Fatal(err)
			}
			state := &appState{options: WebOptions{AgentDir: dir}}
			w := httptest.NewRecorder()
			r := httptest.NewRequest(tc.method, "/api/settings", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			state.settings(w, r)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.status, w.Body.String())
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.stored {
				t.Fatalf("stored = %s, want %s", got, tc.stored)
			}
		})
	}
}

func TestSettingsPutRequiresJSONContentType(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	const stored = `{"theme":"light"}`
	if err := os.WriteFile(path, []byte(stored), 0600); err != nil {
		t.Fatal(err)
	}
	state := &appState{options: WebOptions{AgentDir: dir}}
	w := httptest.NewRecorder()
	state.settings(w, httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"theme":"dark"}`)))
	const body = "Expected request with `Content-Type: application/json`"
	if w.Code != http.StatusUnsupportedMediaType || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Body.String() != body {
		t.Fatalf("response = %d %q %q", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != stored {
		t.Fatalf("stored = %q, want %q", got, stored)
	}
	r := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"theme":"dark"}`))
	r.Header.Set("Content-Type", "application/vnd.beehive+json")
	w = httptest.NewRecorder()
	state.settings(w, r)
	if w.Code != http.StatusOK || w.Body.String() != `{"theme":"dark"}` {
		t.Fatalf("vendor JSON response = %d %q", w.Code, w.Body.String())
	}
}
