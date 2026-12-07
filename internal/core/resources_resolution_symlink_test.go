package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMergeResourcePathsPreservesSymlinkParentTraversal(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(root, "cwd")
	target := filepath.Join(root, "elsewhere", "nested")
	for _, dir := range []string{cwd, target} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(target, filepath.Join(cwd, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "elsewhere", "prompt.md"), []byte("intended context"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "prompt.md"), []byte("wrong context"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"link/../prompt.md", cwd + "/link/../prompt.md"} {
		paths := MergeResourcePaths(nil, []string{input}, cwd)
		prompts := LoadPromptTemplates(LoadPromptTemplatesOptions{Cwd: cwd, PromptPaths: paths})
		if len(prompts) != 1 || prompts[0].Content != "intended context" {
			t.Errorf("%q loaded %#v", input, prompts)
		}
	}
}
