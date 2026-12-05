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

func TestHTMLExportReadsCompleteWindowedHistory(t *testing.T) {
	dir := t.TempDir()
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
	pending := file.AppendMessage(json.RawMessage(`{"role":"user","content":"in-memory tail"}`), stamp)
	worker := NewWorker(WorkerConfig{}, nil)
	worker.Core.Store = file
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
