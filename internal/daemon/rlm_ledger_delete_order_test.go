package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppendDeleteRecordWireOrder(t *testing.T) {
	dir := t.TempDir()
	ledger := NewRLMChildLedger(filepath.Join(dir, "agent"), dir)
	child := filepath.Join(dir, "child.jsonl")
	if err := os.WriteFile(child, nil, 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias.jsonl")
	if err := os.Symlink(child, alias); err != nil {
		t.Fatal(err)
	}
	if err := ledger.AppendDelete("child", alias, RlmLedgerDeleteUser); err != nil {
		t.Fatal(err)
	}
	if err := ledger.AppendDeleteWithUsage("child", alias, RlmLedgerDeleteUser, &SessionUsageSummary{InputTokens: 4, OutputTokens: 5, Cost: 1}, nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(ledger.path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected header and two records: %q", data)
	}
	for i, suffix := range []string{`}`, `,"usage":{"inputTokens":4,"outputTokens":5,"cost":1.0}}`} {
		var row struct {
			At string `json:"at"`
		}
		if err := json.Unmarshal([]byte(lines[i+1]), &row); err != nil {
			t.Fatal(err)
		}
		at, _ := json.Marshal(row.At)
		childJSON, _ := json.Marshal(child)
		want := `{"v":1,"op":"delete","at":` + string(at) + `,"childId":"child","child":` + string(childJSON) + `,"reason":"user"` + suffix
		if lines[i+1] != want {
			t.Errorf("record %d: got %s; want %s", i, lines[i+1], want)
		}
	}
}
