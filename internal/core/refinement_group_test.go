package core

import (
	"os"
	"path/filepath"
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
