package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestInfoReturnsConfiguredBootstrapMetadata(t *testing.T) {
	dir := t.TempDir()
	s := &appState{options: WebOptions{Version: "1.2.3", Cwd: dir, AgentDir: filepath.Join(dir, "agent"), SocketPath: filepath.Join(dir, "daemon.sock")}, scratch: filepath.Join(dir, "scratch")}
	w := httptest.NewRecorder()
	s.info(w, httptest.NewRequest(http.MethodGet, "/api/info", nil))
	var got map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"version": "1.2.3", "cwd": dir, "agentDir": filepath.Join(dir, "agent"), "socketPath": filepath.Join(dir, "daemon.sock"), "exportDir": filepath.Join(dir, "scratch", "exports"), "uploadDir": filepath.Join(dir, "scratch", "uploads")}
	if w.Code != http.StatusOK || !reflect.DeepEqual(got, want) {
		t.Fatalf("status %d, got %#v, want %#v", w.Code, got, want)
	}
}

func TestChangelogDoesNotReadWorkingDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("CHANGELOG.md", []byte("working directory file"), 0600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	new(appState).changelog(w, httptest.NewRequest(http.MethodGet, "/api/changelog", nil))
	var got struct{ Markdown string }
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || got.Markdown == "" || got.Markdown == "working directory file" {
		t.Fatalf("status %d, changelog %q", w.Code, got.Markdown)
	}
}

func TestFilesQueryRejectsDuplicatesAndPreservesEmptyCwd(t *testing.T) {
	s := &appState{options: WebOptions{Cwd: t.TempDir()}}
	for _, target := range []string{
		"/api/files?cwd=a&cwd=b", "/api/files?prefix=a&prefix=b",
		"/api/files?search=a&search=b", "/api/files?cwd=",
	} {
		w := httptest.NewRecorder()
		s.files(w, httptest.NewRequest(http.MethodGet, target, nil))
		want := http.StatusBadRequest
		if target == "/api/files?cwd=" {
			want = http.StatusNotFound
		}
		if w.Code != want {
			t.Errorf("%s: status %d, want %d", target, w.Code, want)
		}
	}
}

func TestReadOnlyMalformedQueryMatchesAxum(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "logs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "logs", "test"), []byte("line"), 0600); err != nil {
		t.Fatal(err)
	}
	s := &appState{options: WebOptions{Cwd: dir, AgentDir: dir}}
	for _, tc := range []struct {
		target  string
		handler http.HandlerFunc
		status  int
		body    string
	}{
		{"/api/files?search=a&search=b", s.files, 400, "Failed to deserialize query string: duplicate field `search`"},
		{"/api/files?prefix=a&cwd=a&cwd=b&prefix=b", s.files, 400, "Failed to deserialize query string: duplicate field `cwd`"},
		{"/api/logs/test?tail=bad&tail=1", s.logs, 400, "Failed to deserialize query string: tail: invalid digit found in string"},
		{"/api/logs/test?tail=1&tail=bad", s.logs, 400, "Failed to deserialize query string: duplicate field `tail`"},
		{"/api/logs/test?tail=", s.logs, 400, "Failed to deserialize query string: tail: cannot parse integer from empty string"},
		{"/api/logs/test?tail=18446744073709551616", s.logs, 400, "Failed to deserialize query string: tail: number too large to fit in target type"},
		{"/api/logs/test?tail=1;foo=2", s.logs, 400, "Failed to deserialize query string: tail: invalid digit found in string"},
		{"/api/logs/test?tail=%2B1", s.logs, 200, "line"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			w := httptest.NewRecorder()
			tc.handler(w, httptest.NewRequest(http.MethodGet, tc.target, nil))
			if w.Code != tc.status || w.Body.String() != tc.body || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
				t.Fatalf("status %d, headers %v, body %q", w.Code, w.Header(), w.Body.String())
			}
		})
	}
}

func TestLogsListExcludesSymlinksToFiles(t *testing.T) {
	dir := t.TempDir()
	logs := filepath.Join(dir, "logs")
	if err := os.Mkdir(logs, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logs, "real"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(logs, "linked")); err != nil {
		t.Fatal(err)
	}
	s := &appState{options: WebOptions{AgentDir: dir}}
	w := httptest.NewRecorder()
	s.logs(w, httptest.NewRequest(http.MethodGet, "/api/logs", nil))
	var got struct {
		Files []struct {
			Name string
			Size int
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := []struct {
		Name string
		Size int
	}{{"real", 4}}
	if !reflect.DeepEqual(got.Files, want) {
		t.Fatalf("got %+v, want %+v", got.Files, want)
	}
}

func TestFileCompletionListsDirectoriesBeforeFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a-file"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "z-directory"), 0700); err != nil {
		t.Fatal(err)
	}
	s := &appState{options: WebOptions{Cwd: dir}}
	w := httptest.NewRecorder()
	s.files(w, httptest.NewRequest(http.MethodGet, "/api/files", nil))
	var got struct {
		Entries []struct {
			Value string
			IsDir bool
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || len(got.Entries) != 2 || got.Entries[0].Value != "z-directory/" || !got.Entries[0].IsDir || got.Entries[1].Value != "a-file" {
		t.Fatalf("status %d, entries: %+v", w.Code, got.Entries)
	}
}

func TestReadLogTailsTextLinesAndRejectsInvalidInput(t *testing.T) {
	dir := t.TempDir()
	logs := filepath.Join(dir, "logs")
	if err := os.Mkdir(logs, 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"mixed.log": "first\r\n<html>last</html>\n", "invalid.log": "\xff"} {
		if err := os.WriteFile(filepath.Join(logs, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := &appState{options: WebOptions{AgentDir: dir}}
	for _, tc := range []struct {
		target string
		status int
		body   string
	}{
		{"mixed.log?tail=1", http.StatusOK, "<html>last</html>"},
		{"mixed.log?tail=2", http.StatusOK, "first\n<html>last</html>"},
		{"mixed.log?tail=-1", http.StatusBadRequest, ""},
		{"invalid.log", http.StatusNotFound, ""},
	} {
		w := httptest.NewRecorder()
		s.logs(w, httptest.NewRequest(http.MethodGet, "/api/logs/"+tc.target, nil))
		if w.Code != tc.status || (tc.status == http.StatusOK && (w.Body.String() != tc.body || w.Header().Get("Content-Type") != "text/plain; charset=utf-8")) {
			t.Errorf("%s: status %d, content type %q, body %q", tc.target, w.Code, w.Header().Get("Content-Type"), w.Body.String())
		}
	}
}

func TestSettingsRejectsNullPatchWithoutChangingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := []byte(`{"theme":"dark"}`)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	s := &appState{options: WebOptions{AgentDir: dir}}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader("null"))
	r.Header.Set("Content-Type", "application/json")
	s.settings(w, r)
	got, err := os.ReadFile(path)
	if err != nil || w.Code != http.StatusBadRequest || string(got) != string(original) {
		t.Fatalf("status %d, file %q, error %v", w.Code, got, err)
	}
}

func TestGroupUpdateRequiresLabel(t *testing.T) {
	dir := t.TempDir()
	s := &appState{options: WebOptions{AgentDir: dir}}
	w := httptest.NewRecorder()
	s.groups(w, httptest.NewRequest(http.MethodPut, "/api/groups", strings.NewReader(`{"sessionId":"session-1","label":"existing"}`)))
	if w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	for _, body := range []string{`{"sessionId":"session-1"}`, `{"sessionId":"session-1","label":null}`} {
		w = httptest.NewRecorder()
		s.groups(w, httptest.NewRequest(http.MethodPut, "/api/groups", strings.NewReader(body)))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("body %s: status %d", body, w.Code)
		}
		w = httptest.NewRecorder()
		s.groups(w, httptest.NewRequest(http.MethodGet, "/api/groups", nil))
		if w.Body.String() != `{"session-1":"existing"}` {
			t.Fatalf("changed group: %s", w.Body.String())
		}
	}
}

func TestReadOnlyFileErrorsMatchRustResponses(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("expected error strings are from Linux")
	}
	dir := t.TempDir()
	s := &appState{options: WebOptions{Cwd: filepath.Join(dir, "missing"), AgentDir: dir}, scratch: dir}
	if err := os.MkdirAll(filepath.Join(dir, "exports", "directory"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "logs", "invalid"), []byte{0xff}, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		target  string
		handler http.HandlerFunc
		body    string
	}{
		{"/api/files", s.files, "No such file or directory (os error 2)"},
		{"/api/download/missing", s.download, "No such file or directory (os error 2)"},
		{"/api/download/directory", s.download, "Is a directory (os error 21)"},
		{"/api/logs/missing", s.logs, "No such file or directory (os error 2)"},
		{"/api/logs/invalid", s.logs, "stream did not contain valid UTF-8"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			w := httptest.NewRecorder()
			tc.handler(w, httptest.NewRequest(http.MethodGet, tc.target, nil))
			if w.Code != http.StatusNotFound || w.Body.String() != tc.body || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Header().Get("Content-Disposition") != "" {
				t.Fatalf("status %d, headers %v, body %q", w.Code, w.Header(), w.Body.String())
			}
		})
	}
}

func TestPlainName(t *testing.T) {
	for _, n := range []string{"x.txt", ".hidden"} {
		if !plainName(n) {
			t.Errorf("expected safe %q", n)
		}
	}
	for _, n := range []string{"", ".", "..", "../secret", "a\\b"} {
		if plainName(n) {
			t.Errorf("accepted unsafe %q", n)
		}
	}
}

func TestSearchMatchesPrioritizesBasenamesAndSkipsBuildTrees(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"src/deep", "target", "node_modules"} {
		if e := os.MkdirAll(filepath.Join(root, dir), 0700); e != nil {
			t.Fatal(e)
		}
	}
	for _, name := range []string{"src/deep/main.rs", "src/domain.rs", "target/main.o", "node_modules/main.js", "main.toml"} {
		if e := os.WriteFile(filepath.Join(root, name), nil, 0600); e != nil {
			t.Fatal(e)
		}
	}
	got := searchMatches(root, "main")
	want := []string{"main.toml", "src/deep/main.rs", "src/domain.rs"}
	if len(got) != len(want) {
		t.Fatalf("got %#v", got)
	}
	for i := range want {
		if got[i].path != want[i] {
			t.Fatalf("got %#v", got)
		}
	}
}

func TestFileSearchFollowsDirectorySymlinksAndMatchesUnicodeSubsequence(t *testing.T) {
	root := t.TempDir()
	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "éclair.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	s := &appState{options: WebOptions{Cwd: root}}
	w := httptest.NewRecorder()
	s.files(w, httptest.NewRequest(http.MethodGet, "/api/files?search=%C3%A9t", nil))
	var got struct {
		Entries []struct {
			Value string
			Path  string
			IsDir bool
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := []struct {
		Value string
		Path  string
		IsDir bool
	}{{"linked/éclair.txt", filepath.Join(root, "linked", "éclair.txt"), false}}
	if w.Code != http.StatusOK || !reflect.DeepEqual(got.Entries, want) {
		t.Fatalf("status %d, got %+v, want %+v", w.Code, got.Entries, want)
	}
}
