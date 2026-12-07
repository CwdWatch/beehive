package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppendRenameRecordWireOrder(t *testing.T) {
	dir := t.TempDir()
	ledger := NewRLMChildLedger(filepath.Join(dir, "agent"), dir)
	child := filepath.Join(dir, "child.jsonl")
	if err := os.WriteFile(child, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := ledger.AppendRename("child-id", child, "new name"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(ledger.path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected header and rename: %q", data)
	}
	var row struct {
		At string `json:"at"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &row); err != nil {
		t.Fatal(err)
	}
	at, _ := json.Marshal(row.At)
	path, _ := json.Marshal(child)
	want := `{"v":1,"op":"rename","at":` + string(at) + `,"childId":"child-id","child":` + string(path) + `,"name":"new name"}`
	if lines[1] != want {
		t.Errorf("got %s; want %s", lines[1], want)
	}
}
