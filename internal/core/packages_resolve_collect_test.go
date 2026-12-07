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

func TestPackageManifestAcceptsExplicitNonMarkdownFiles(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"package.json":          `{"beehive":{"skills":["tool.py"],"prompts":["templates/*.txt"]}}`,
		"tool.py":               "print(1)",
		"templates/message.txt": "hello",
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	acc := ResourceAccumulator{}
	collectPackageResources(root, &acc, nil, PathMetadata{})
	if len(acc.Skills.entries) != 1 || acc.Skills.entries[0].path != filepath.Join(root, "tool.py") ||
		len(acc.Prompts.entries) != 1 || acc.Prompts.entries[0].path != filepath.Join(root, "templates", "message.txt") {
		t.Fatalf("manifest resources: skills=%v prompts=%v", acc.Skills.entries, acc.Prompts.entries)
	}
}

func TestPackageConventionPathCountsWhenItIsAFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "prompts"), []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	acc := ResourceAccumulator{}
	if !collectPackageResources(root, &acc, nil, PathMetadata{}) {
		t.Fatal("existing convention path must count as a package contribution")
	}
	if len(acc.Prompts.entries) != 0 {
		t.Fatalf("unexpected prompts: %v", acc.Prompts.entries)
	}
}
