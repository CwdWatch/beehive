package web

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPlainName(t *testing.T) {
	for _, n := range []string{"x.txt", ".hidden"} {
		if !plainName(n) {
			t.Errorf("expected safe %q", n)
		}
	}
	for _, n := range []string{"", ".", "..", "../secret", "a\\b"} {
		if plainName(n) {
			t.Errorf("accepted unsafe %q", n)
		}
	}
}

func TestSearchMatchesPrioritizesBasenamesAndSkipsBuildTrees(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"src/deep", "target", "node_modules"} {
		if e := os.MkdirAll(filepath.Join(root, dir), 0700); e != nil {
			t.Fatal(e)
		}
	}
	for _, name := range []string{"src/deep/main.rs", "src/domain.rs", "target/main.o", "node_modules/main.js", "main.toml"} {
		if e := os.WriteFile(filepath.Join(root, name), nil, 0600); e != nil {
			t.Fatal(e)
		}
	}
	got := searchMatches(root, "main")
	want := []string{"main.toml", "src/deep/main.rs", "src/domain.rs"}
	if len(got) != len(want) {
		t.Fatalf("got %#v", got)
	}
	for i := range want {
		if got[i].path != want[i] {
			t.Fatalf("got %#v", got)
		}
	}
}
