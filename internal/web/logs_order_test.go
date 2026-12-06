package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

func TestLogsListUsesDirectoryOrder(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "logs")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"z.log", "a.log", "m.log"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	type logFile struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	}
	want := make([]logFile, 0, len(entries))
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, entry.Name())
		want = append(want, logFile{entry.Name(), info.Size()})
	}
	if sort.StringsAreSorted(names) {
		t.Skip("filesystem returned sorted directory order")
	}
	s := &appState{options: WebOptions{AgentDir: root}}
	w := httptest.NewRecorder()
	s.logs(w, httptest.NewRequest(http.MethodGet, "/api/logs", nil))
	var got struct {
		Dir   string    `json:"dir"`
		Files []logFile `json:"files"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || got.Dir != dir || !reflect.DeepEqual(got.Files, want) {
		t.Fatalf("status %d, got %+v, want dir %q files %+v", w.Code, got, dir, want)
	}
}
