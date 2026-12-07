package daemon

import (
	"context"
	"encoding/json"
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
	for i, factory := range []*RlmFactoryTag{nil, {SpecID: "spec", RunID: "run", StateID: "state"}} {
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
			want += `,"factory":{"runId":"run","specId":"spec","stateId":"state"}`
		}
		want += "}"
		if tail[1] != want {
			t.Errorf("record = %s; want suffix %s", line, want)
		}
	}
}

func TestFactorySpawnAdmissionPersistsOrderedTag(t *testing.T) {
	dir := t.TempDir()
	ledger := NewRLMChildLedger(dir, filepath.Join(dir, "sessions"))
	s := &Supervisor{options: SupervisorOptions{AgentDir: dir}, rlmLedger: ledger}
	parent := filepath.Join(dir, "parent.jsonl")
	child := filepath.Join(dir, "child.jsonl")
	if err := os.Symlink(dir, filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias", "child.jsonl")
	payload, err := json.Marshal(map[string]any{"name": "worker", "config": map[string]any{"sessionDir": dir}, "runtimeMetadata": map[string]any{"kind": "subagent", "rlmChildId": "sub-id", "parentSessionFile": parent, "rlmDepth": 1, "factory": map[string]string{"runId": "run", "specId": "spec", "stateId": "state"}}})
	if err != nil {
		t.Fatal(err)
	}
	summary, err := json.Marshal(map[string]string{"sessionFile": alias, "sessionName": "worker"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.recordRlmChildAdmission(context.Background(), DaemonCommand{Type: "create", Payload: payload}, summary); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(ledger.LedgerPath())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("records: %s", data)
	}
	prefix := `{"v":1,"op":"spawn","at":"`
	if !strings.HasPrefix(lines[1], prefix) {
		t.Fatalf("record order: %s", lines[1])
	}
	parts := strings.SplitN(strings.TrimPrefix(lines[1], prefix), `",`, 2)
	want := fmt.Sprintf(`"childId":"sub-id","parent":%q,"child":%q,"depth":1,"name":"worker","factory":{"runId":"run","specId":"spec","stateId":"state"}}`, parent, child)
	if len(parts) != 2 || parts[1] != want {
		t.Fatalf("record = %s; want suffix %s", lines[1], want)
	}
	if err := ledger.AppendSpawn(RlmSpawnInput{ChildID: "other", Parent: parent, Child: alias, Depth: 1, Name: "other"}); err == nil {
		t.Fatal("duplicate canonical child was accepted")
	}
	edges, errs, err := ledger.Read()
	if err != nil || len(errs) != 0 || len(edges) != 1 || edges[0].Factory == nil || *edges[0].Factory != (RlmFactoryTag{RunID: "run", SpecID: "spec", StateID: "state"}) {
		t.Fatalf("replayed edges = %+v, errors = %v, err = %v", edges, errs, err)
	}
}
