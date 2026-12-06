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
		deps := ""
		if dep != "" {
			deps = "dependencies = [\n\"" + dep + "\",\n]"
		}
		body := "[project]\nnamespace = \"unrelated\"\nname = \"" + project + "\"\n" + deps + "\n"
		file := filepath.Join(p, "pyproject.toml")
		if e := os.WriteFile(file, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
		return KernelPythonSkill{Name: name, ImportName: name, PackagePath: p, PyprojectPath: file}
	}
	for _, tc := range []struct {
		name           string
		backDependency string
	}{
		{name: "one way"},
		{name: "cycle", backDependency: "main-tool"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main := writeSkill("main", "main-tool", "shared-lib>=1")
			shared := writeSkill("shared_lib", "shared-lib", tc.backDependency)
			got := NormalizePythonSkills([]KernelPythonSkill{main})
			want := []BootstrapPythonSkill{toBootstrapSkill(main), toBootstrapSkill(shared)}
			if !slices.Equal(got, want) {
				t.Fatalf("skills = %#v, want %#v", got, want)
			}
		})
	}
}
