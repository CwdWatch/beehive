package core

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestNormalizePythonSkillsIncludesSiblingDependencies(t *testing.T) {
	dir := t.TempDir()
	writeSkill := func(name, project, dep string) KernelPythonSkill {
		p := filepath.Join(dir, name)
		if e := os.MkdirAll(p, 0700); e != nil {
			t.Fatal(e)
		}
		body := "[project]\nnamespace = \"unrelated\"\nname = \"" + project + "\"\n" + dep + "\n"
		file := filepath.Join(p, "pyproject.toml")
		if e := os.WriteFile(file, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
		return KernelPythonSkill{Name: name, ImportName: name, PackagePath: p, PyprojectPath: file}
	}
	for _, tc := range []struct {
		name     string
		forward  string
		backward string
	}{
		{name: "multiline", forward: "dependencies = [\n\"shared-lib>=1\",\n]"},
		{name: "inline", forward: `dependencies = ["shared-lib>=1"]`},
		{name: "cycle", forward: "dependencies = [\n\"shared-lib>=1\",\n]", backward: "dependencies = [\n\"main-tool\",\n]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main := writeSkill("main", "main-tool", tc.forward)
			shared := writeSkill("shared_lib", "shared-lib", tc.backward)
			got := NormalizePythonSkills([]KernelPythonSkill{main})
			want := []BootstrapPythonSkill{toBootstrapSkill(main), toBootstrapSkill(shared)}
			if !slices.Equal(got, want) {
				t.Fatalf("skills = %#v, want %#v", got, want)
			}
		})
	}
}
