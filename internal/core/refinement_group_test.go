package core

import (
	"context"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/db"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestGroupLookupResolvesRootSessionAndPreservesUnicodeNumbers(t *testing.T) {
	agentDir := t.TempDir()
	labels := filepath.Join(agentDir, groupLabelsDirName)
	if err := os.MkdirAll(labels, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(labels, "root-1"), []byte("Side Projects\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	artifactDir := filepath.Join(agentDir, sessionArtifactsDirName, "root-1", sessionArtifactsDirName, "child-9")
	lookup, ok := GroupLookupForArtifactDir(agentDir, artifactDir)
	if !ok || lookup.RootSessionID != "root-1" {
		t.Fatalf("group lookup failed: %+v, ok=%v", lookup, ok)
	}
	group, ok := lookup.Resolve()
	if !ok || group.Name != "Side Projects" || group.Dir != filepath.Join(agentDir, "harness", groupStoresDirName, "Side-Projects") {
		t.Fatalf("unexpected group: %+v, ok=%v", group, ok)
	}
	if got, want := GetGroupHarnessStateDir(agentDir, "Project Ⅳ"), filepath.Join(agentDir, "harness", groupStoresDirName, "Project-Ⅳ"); got != want {
		t.Fatalf("unicode-number slug mismatch: got %q want %q", got, want)
	}
}

func TestGroupRefinementHistoryReadsRustRecord(t *testing.T) {
	agentDir := t.TempDir()
	labels := filepath.Join(agentDir, groupLabelsDirName)
	if err := os.MkdirAll(labels, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(labels, "root"), []byte("Project"), 0o600); err != nil {
		t.Fatal(err)
	}
	lookup, ok := GroupLookupForArtifactDir(agentDir, filepath.Join(agentDir, sessionArtifactsDirName, "root"))
	if !ok {
		t.Fatal("group lookup failed")
	}
	group, ok := lookup.Resolve()
	if !ok {
		t.Fatal("group resolution failed")
	}
	if err := os.MkdirAll(group.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	row := `{"id":"rust-group","summary":"summary","rationale":"reason","expectedOutcome":"outcome","appliedEdits":[],"harnessStatePath":"state","scope":"group"}`
	if err := os.WriteFile(GetRefinementHistoryPath(group.Dir), []byte(row+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := importRefinementHistory(context.Background(), agentDir, d); err != nil {
		t.Fatal(err)
	}
	history := LoadGlobalRefinementHistory(group.Dir)
	if len(history) != 1 || history[0].Scope == nil || *history[0].Scope != HarnessScopeGroup {
		t.Fatalf("unexpected history: %+v", history)
	}
	got, err := json.Marshal(history[0])
	if err != nil {
		t.Fatal(err)
	}
	var gotFields, wantFields map[string]json.RawMessage
	if err := json.Unmarshal(got, &gotFields); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(row), &wantFields); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotFields, wantFields) {
		t.Fatalf("Rust record changed on readback: got %s, want %s", got, row)
	}
}
