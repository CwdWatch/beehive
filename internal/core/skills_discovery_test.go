package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPythonSkillDetectionRequiresRegularFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "test-skill")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	skillFile := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(skillFile, []byte("---\nname: test-skill\ndescription: demo\n---\nbody"), 0o600); err != nil {
		t.Fatal(err)
	}
	pyproject := filepath.Join(dir, "pyproject.toml")
	if err := os.Mkdir(pyproject, 0o700); err != nil {
		t.Fatal(err)
	}
	packageInit := filepath.Join(dir, "src", "test_skill", "__init__.py")
	if err := os.MkdirAll(filepath.Dir(packageInit), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(packageInit, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	skill, diagnostics := loadSkillFromFile(skillFile, "user")
	if skill == nil || skill.Kind != SkillMarkdown || len(diagnostics) != 0 {
		t.Fatalf("directory pyproject.toml detected as Python: skill=%#v diagnostics=%#v", skill, diagnostics)
	}

	if err := os.Remove(pyproject); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pyproject, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(packageInit); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(packageInit, 0o700); err != nil {
		t.Fatal(err)
	}
	skill, diagnostics = loadSkillFromFile(skillFile, "user")
	if skill == nil || skill.Kind != SkillMarkdown || len(diagnostics) != 1 || !strings.Contains(diagnostics[0].Message, "__init__.py not found") {
		t.Fatalf("directory __init__.py detection mismatch: skill=%#v diagnostics=%#v", skill, diagnostics)
	}

	if err := os.Remove(packageInit); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(packageInit, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	skill, diagnostics = loadSkillFromFile(skillFile, "user")
	if skill == nil || skill.Kind != SkillPython || skill.Python == nil || len(diagnostics) != 0 {
		t.Fatalf("regular Python files not detected: skill=%#v diagnostics=%#v", skill, diagnostics)
	}
}

func TestLoadSkillsDiagnosticsFollowDiscoveryThenCollisionThenImportOrder(t *testing.T) {
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	project := filepath.Join(root, "project")
	writeSkill := func(base, dir, name string, python bool) {
		t.Helper()
		path := filepath.Join(base, dir)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: demo\n---\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if python {
			pkg := filepath.Join(path, "src", pythonImportName(name))
			if err := os.MkdirAll(pkg, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(path, "pyproject.toml"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(pkg, "__init__.py"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	userSkills := filepath.Join(agent, "skills")
	projectSkills := filepath.Join(project, ConfigDirName, "skills")
	writeSkill(userSkills, "a-b", "a-b", true)
	writeSkill(userSkills, "a_b", "a_b", true)
	writeSkill(projectSkills, "a-b", "a-b", false)
	result := LoadSkills(LoadSkillsOptions{Cwd: project, AgentDir: agent, IncludeDefaults: true, SkillPaths: []string{"missing"}})
	if len(result.Diagnostics) != 4 || !strings.Contains(result.Diagnostics[0].Message, "invalid characters") || result.Diagnostics[1].Message != "skill path does not exist" || result.Diagnostics[2].Type != "collision" || !strings.Contains(result.Diagnostics[3].Message, "python import name") {
		t.Fatalf("unexpected diagnostics order: %#v", result.Diagnostics)
	}
}

func TestLoadSkillWithDateDescription(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "date-skill")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(file, []byte("---\nname: date-skill\ndescription: 2026-12-07\n---\nbody"), 0o600); err != nil {
		t.Fatal(err)
	}
	result := LoadSkillsFromDir(dir, "user")
	if len(result.Skills) != 1 || result.Skills[0].Description != "2026-12-07" || len(result.Diagnostics) != 0 {
		t.Fatalf("date description was not discovered as a string: %#v", result)
	}
}
