package core

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLoadProjectContextFiles(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	cwd := filepath.Join(project, "child")
	agent := filepath.Join(root, "agent")
	for _, dir := range []string{cwd, agent} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fixtures := map[string][]byte{
		filepath.Join(agent, "AGENTS.md"):   []byte("global"),
		filepath.Join(project, "AGENTS.md"): {0xff},
		filepath.Join(project, "CLAUDE.md"): []byte("project"),
		filepath.Join(cwd, "AGENTS.md"):     []byte("child"),
		filepath.Join(cwd, "CLAUDE.md"):     []byte("ignored"),
	}
	for path, content := range fixtures {
		if err := os.WriteFile(path, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := []ContextFile{
		{Path: filepath.Join(agent, "AGENTS.md"), Content: "global"},
		{Path: filepath.Join(project, "CLAUDE.md"), Content: "project"},
		{Path: filepath.Join(cwd, "AGENTS.md"), Content: "child"},
	}
	if got := LoadProjectContextFiles(cwd, agent); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	want = []ContextFile{want[1], want[2]}
	if got := LoadProjectContextFiles(cwd, project); !reflect.DeepEqual(got, want) {
		t.Fatalf("deduplication: got %#v, want %#v", got, want)
	}
}
