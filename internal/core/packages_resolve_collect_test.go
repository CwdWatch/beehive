package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPackageCollectionAppliesUserFilterAsDisabledReason(t *testing.T) {
	root := t.TempDir()
	skills := filepath.Join(root, "skills")
	if e := os.MkdirAll(skills, 0755); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"keep.md", "other.md"} {
		if e := os.WriteFile(filepath.Join(skills, name), []byte("# x"), 0644); e != nil {
			t.Fatal(e)
		}
	}
	manifest := `{"beehive":{"skills":["skills/*.md"]}}`
	if e := os.WriteFile(filepath.Join(root, "package.json"), []byte(manifest), 0644); e != nil {
		t.Fatal(e)
	}
	patterns := []string{"skills/keep.md"}
	filter := &PackageFilter{Skills: &patterns}
	acc := ResourceAccumulator{}
	meta := PathMetadata{Source: PackageResourceSource("npm:sample"), Scope: ScopeUser, Origin: PackageOrigin, BaseDir: root}
	if !collectPackageResources(root, &acc, filter, meta) {
		t.Fatal("filter should count as a contribution")
	}
	got := acc.Skills.entries
	if len(got) != 2 {
		t.Fatalf("got %d resources", len(got))
	}
	enabled := map[string]bool{}
	for _, entry := range got {
		enabled[filepath.Base(entry.path)] = entry.disabled == nil
	}
	if !enabled["keep.md"] || enabled["other.md"] {
		t.Fatalf("enabled state=%v", enabled)
	}
}
