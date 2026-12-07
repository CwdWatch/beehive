package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppendSpawnRecordBytes(t *testing.T) {
	dir := t.TempDir()
	ledger := NewRLMChildLedger(filepath.Join(dir, "agent"), dir)
	parent := filepath.Join(dir, "parent.jsonl")
	for i, factory := range []*RlmFactoryTag{nil, {SpecID: "spec", RunID: "run"}} {
		child := filepath.Join(dir, fmt.Sprintf("child%d.jsonl", i))
		if err := ledger.AppendSpawn(RlmSpawnInput{ChildID: fmt.Sprintf("id%d", i), Parent: parent, Child: child, Depth: 1, Name: "child", Factory: factory}); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(ledger.LedgerPath())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d lines: %s", len(lines), data)
	}
	for i := range 2 {
		line := lines[i+1]
		prefix := `{"v":1,"op":"spawn","at":"`
		if !strings.HasPrefix(line, prefix) {
			t.Fatalf("record order: %s", line)
		}
		tail := strings.SplitN(strings.TrimPrefix(line, prefix), `",`, 2)
		if len(tail) != 2 || tail[0] == "" {
			t.Fatalf("missing timestamp: %s", line)
		}
		want := fmt.Sprintf(`"childId":"id%d","parent":%q,"child":%q,"depth":1,"name":"child"`, i, parent, filepath.Join(dir, fmt.Sprintf("child%d.jsonl", i)))
		if i == 1 {
			want += `,"factory":{"specId":"spec","runId":"run"}`
		}
		want += "}"
		if tail[1] != want {
			t.Errorf("record = %s; want suffix %s", line, want)
		}
	}
}
