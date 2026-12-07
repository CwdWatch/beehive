package core

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPackageResourceDiscoveryHonorsIgnoreRulesAndSkillBoundary(t *testing.T) {
	root := t.TempDir()
	makeFile := func(name, content string) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	makeFile(".gitignore", "hidden/\n")
	makeFile("visible.md", "")
	makeFile("hidden/no.md", "")
	makeFile("bundle/SKILL.md", "")
	makeFile("bundle/nested/SKILL.md", "")
	got := collectFiles(root, markdownFile)
	want := []string{filepath.Join(root, "bundle", "SKILL.md"), filepath.Join(root, "bundle", "nested", "SKILL.md"), filepath.Join(root, "visible.md")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("collectFiles()=%v, want %v", got, want)
	}
	skills := collectSkillEntries(root, beehiveSkillDiscovery)
	want = []string{filepath.Join(root, "bundle", "SKILL.md"), filepath.Join(root, "visible.md")}
	if !reflect.DeepEqual(skills, want) {
		t.Fatalf("collectSkillEntries()=%v, want %v", skills, want)
	}
}

func TestPackageDiscoveryIgnoreEscapedGlob(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		".gitignore":       "literal\\*.md\n",
		"literal*.md":      "",
		"literal-other.md": "",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{filepath.Join(root, "literal-other.md")}
	if got := collectFiles(root, markdownFile); !reflect.DeepEqual(got, want) {
		t.Fatalf("collectFiles() = %v, want %v", got, want)
	}
}

func TestPackageDiscoveryDoubleStarWithinComponent(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"docs/foobar.md", "docs/foo/subbar.md"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("docs/foo**bar.md\n"), 0600); err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(root, "docs/foo/subbar.md")}
	if got := collectFiles(root, markdownFile); !reflect.DeepEqual(got, want) {
		t.Fatalf("collectFiles() = %v, want %v", got, want)
	}
}

func TestReadBeehiveManifestNullResourceArrays(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"beehive":{"skills":null,"prompts":["a",null,42]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	prompts := []string{"a"}
	want := &BeehiveManifest{Prompts: &prompts}
	if got := readBeehiveManifest(root); !reflect.DeepEqual(got, want) {
		t.Fatalf("readBeehiveManifest() = %#v, want %#v", got, want)
	}
}
