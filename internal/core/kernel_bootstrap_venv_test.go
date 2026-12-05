package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDisplacesInstallMatchesImportOrDistributionIdentity(t *testing.T) {
	root := t.TempDir()
	project := func(dir, name string) BootstrapPythonSkill {
		t.Helper()
		path := filepath.Join(root, dir)
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(path, "pyproject.toml")
		if err := os.WriteFile(file, []byte("[project]\nname = \""+name+"\"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return BootstrapPythonSkill{ImportName: dir, PackagePath: path, PyprojectPath: file}
	}
	sameImportOld := project("old-import", "alpha")
	sameImportNew := project("new-import", "beta")
	sameProjectOld := project("old-project", "Example_Pkg")
	sameProjectNew := project("new-project", "example-pkg")
	cases := []struct {
		name            string
		existing, skill BootstrapPythonSkill
		want            bool
	}{
		{"same package", sameImportOld, sameImportOld, false},
		{"same import", sameImportOld, sameImportNew, true},
		{"normalized distribution name", sameProjectOld, sameProjectNew, true},
		{"different installs", sameImportOld, sameProjectNew, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := displacesInstall(tc.existing, tc.skill); got != tc.want {
				t.Fatalf("displacesInstall()=%v, want %v", got, tc.want)
			}
		})
	}
}
