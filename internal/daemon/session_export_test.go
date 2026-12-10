package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestWindowedJSONLExportRechainsRootWithNullParent(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "source.jsonl")
	const stamp = "2026-01-01T00:00:00.000Z"
	first := store.AppendMessage(json.RawMessage(`{"role":"user","content":"root"}`), stamp)
	leaf := store.AppendMessage(json.RawMessage(`{"role":"assistant","content":"reply"}`), stamp)
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	store.Entries, store.byID = store.Entries[1:], map[string]int{leaf: 0}
	store.SetWindowView(SessionWindowView{LoadedEntries: 1, RetainedIDs: map[string]bool{leaf: true}})
	t.Cleanup(store.ClearWindowView)
	dest := filepath.Join(dir, "export.jsonl")
	snapshot, err := snapshotJSONLExport(store)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.BranchTo(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := writeJSONLExport(snapshot, dir, &dest); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if len(lines) != 3 {
		t.Fatalf("exported rows: %s", body)
	}
	want := []string{
		`{"type":"message","id":"` + first + `","parentId":null,"timestamp":"` + stamp + `","message":{"role":"user","content":"root"}}`,
		`{"type":"message","id":"` + leaf + `","parentId":"` + first + `","timestamp":"` + stamp + `","message":{"role":"assistant","content":"reply"}}`,
	}
	for i := range want {
		if lines[i+1] != want[i] {
			t.Errorf("row %d: got %s, want %s", i, lines[i+1], want[i])
		}
	}
}

func TestHTMLExportReadsCompleteWindowedHistory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	file := NewSessionFile(dir, nil, 0)
	file.Path = filepath.Join(dir, "source.jsonl")
	const stamp = "2026-01-01T00:00:00.000Z"
	first := file.AppendMessage(json.RawMessage(`{"role":"user","content":"older history"}`), stamp)
	latest := file.AppendMessage(json.RawMessage(`{"role":"user","content":"newer history"}`), stamp)
	if err := file.Rewrite(); err != nil {
		t.Fatal(err)
	}
	file.Entries, file.byID = file.Entries[1:], map[string]int{latest: 0}
	file.SetWindowView(SessionWindowView{LoadedEntries: 1, RetainedIDs: map[string]bool{latest: true}})
	t.Cleanup(file.ClearWindowView)
	pending, err := file.PersistEntry("message", map[string]json.RawMessage{"message": json.RawMessage(`{"role":"user","content":"in-memory tail"}`)}, stamp)
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{}, nil)
	worker.Core.Store = file
	setCreatedForTest(worker)
	dest := filepath.Join(dir, "out.html")
	request, _ := json.Marshal(map[string]string{"outputPath": dest})
	if result := worker.HandleExportHTML(context.Background(), request); !result.Success {
		t.Fatal(responseError(result))
	}
	html, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	_, tail, ok := strings.Cut(string(html), `<script id="session-data" type="application/json">`)
	if !ok {
		t.Fatal("missing viewer data")
	}
	payload, _, _ := strings.Cut(tail, "</script>")
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatal(err)
	}
	var data core.SessionExportData
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Entries) != 3 || !strings.Contains(string(data.Entries[0]), first) || !strings.Contains(string(data.Entries[2]), pending) || data.LeafID == nil || *data.LeafID != pending || len(file.Entries) != 2 {
		t.Fatalf("exported incomplete history or changed the resident window: %s", raw)
	}
}

func TestExportPreservesEmptyActiveLeaf(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.jsonl")
	data := `{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/"}` + "\n" +
		`{"type":"message","id":"","parentId":null,"timestamp":"2026-01-01T00:00:00.000Z","message":{"role":"user","content":"hello"}}` + "\n"
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(data), "\n")
	if err := transcripts.Replace(context.Background(), core.SessionIDFromRef(source), lines[0], lines[1:]); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionFile(source)
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{}, nil)
	worker.Core.Store = store
	setCreatedForTest(worker)
	dest := filepath.Join(dir, "out.html")
	request, _ := json.Marshal(map[string]string{"outputPath": dest})
	if result := worker.HandleExportHTML(context.Background(), request); !result.Success {
		t.Fatal(responseError(result))
	}
	html, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	_, tail, ok := strings.Cut(string(html), `<script id="session-data" type="application/json">`)
	if !ok {
		t.Fatal("missing viewer data")
	}
	payload, _, _ := strings.Cut(tail, "</script>")
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatal(err)
	}
	var exported core.SessionExportData
	if err := json.Unmarshal(raw, &exported); err != nil {
		t.Fatal(err)
	}
	if exported.LeafID == nil || *exported.LeafID != "" {
		t.Fatalf("empty active leaf lost: %s", raw)
	}
}

func TestJSONLExportHeaderPreservesLiteralCharacters(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "out.jsonl")
	cwd := "project<&> name"
	if _, err := writeJSONLExport(jsonlExportSnapshot{id: "id<&>"}, cwd, &dest); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"id":"id<&>"`) || !strings.Contains(string(data), `"cwd":"project<&> name"`) {
		t.Fatalf("header escaped characters unlike Rust: %s", data)
	}
}
