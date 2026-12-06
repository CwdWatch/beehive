package web

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func embeddedEntryScript(t *testing.T) string {
	t.Helper()
	index, err := bundle.ReadFile("assets/index.html")
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`src="(/assets/[^"/]+\.js)"`).FindSubmatch(index)
	if len(match) != 2 {
		t.Fatal("embedded index does not reference its entry script")
	}
	return string(match[1])
}

func TestAssetsSPAAndAPIHandling(t *testing.T) {
	state := &appState{}
	for _, tc := range []struct {
		path, wantType, wantCache string
		status                    int
	}{{"/", "text/html; charset=utf-8", "no-cache", 200}, {"/missing/route", "text/html; charset=utf-8", "no-cache", 200}, {"/api/missing", "", "", 404}, {embeddedEntryScript(t), "text/javascript; charset=utf-8", "public, max-age=31536000, immutable", 200}} {
		req := httptest.NewRequest("GET", tc.path, nil)
		w := httptest.NewRecorder()
		state.serveAssets(w, req)
		if w.Code != tc.status {
			t.Errorf("%s status=%d", tc.path, w.Code)
		}
		if tc.wantType != "" && !strings.HasPrefix(w.Header().Get("Content-Type"), tc.wantType) {
			t.Errorf("%s content type=%q", tc.path, w.Header().Get("Content-Type"))
		}
		if tc.wantCache != "" && w.Header().Get("Cache-Control") != tc.wantCache {
			t.Errorf("%s cache=%q", tc.path, w.Header().Get("Cache-Control"))
		}
	}
}
func TestMissingAPIAssetHasEmptyBody(t *testing.T) {
	w := httptest.NewRecorder()
	(&appState{}).serveAssets(w, httptest.NewRequest("GET", "/api/missing", nil))
	if w.Code != 404 || w.Body.Len() != 0 || w.Header().Get("Content-Type") != "" {
		t.Fatalf("status=%d body=%q content type=%q", w.Code, w.Body.String(), w.Header().Get("Content-Type"))
	}
}

func TestAssetsPreserveURIPath(t *testing.T) {
	state := &appState{}
	index := httptest.NewRecorder()
	state.serveAssets(index, httptest.NewRequest("GET", "/", nil))
	for _, path := range []string{"/assets/.." + embeddedEntryScript(t), strings.Replace(embeddedEntryScript(t), "/assets/", "/%61ssets/", 1)} {
		w := httptest.NewRecorder()
		state.serveAssets(w, httptest.NewRequest("GET", path, nil))
		if w.Code != index.Code || w.Body.String() != index.Body.String() || w.Header().Get("Content-Type") != index.Header().Get("Content-Type") || w.Header().Get("Cache-Control") != index.Header().Get("Cache-Control") {
			t.Errorf("%s: status=%d content-type=%q cache=%q", path, w.Code, w.Header().Get("Content-Type"), w.Header().Get("Cache-Control"))
		}
	}
}

func TestAssetContentTypes(t *testing.T) {
	for ext, want := range map[string]string{"html": "text/html; charset=utf-8", "mjs": "text/javascript; charset=utf-8", "map": "application/json", "woff": "font/woff", "bin": "application/octet-stream"} {
		if got := assetContentType("file." + ext); got != want {
			t.Errorf("%s: got %q want %q", ext, got, want)
		}
	}
}
