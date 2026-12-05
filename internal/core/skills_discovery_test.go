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
