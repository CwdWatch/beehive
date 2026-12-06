package core

import (
	"os"
	"path/filepath"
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
	main := writeSkill("main", "main-tool", "shared-lib>=1")
	_ = writeSkill("shared_lib", "shared-lib", "")
	got := NormalizePythonSkills([]KernelPythonSkill{main})
	if len(got) != 2 {
		t.Fatalf("skills=%#v", got)
	}
	if got[0].ImportName != "main" && got[1].ImportName != "main" {
		t.Fatalf("main skill missing: %#v", got)
	}
	if got[0].ImportName != "shared_lib" && got[1].ImportName != "shared_lib" {
		t.Fatalf("sibling missing: %#v", got)
	}
}
