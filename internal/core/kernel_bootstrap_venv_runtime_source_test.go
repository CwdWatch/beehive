package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveRuntimeSourceManifest(t *testing.T) {
	cases := []struct {
		name     string
		manifest string
		valid    bool
	}{
		{"project name with whitespace", "[project]\nname=\"beehive-runtime\"\n", true},
		{"dotted project name", "project.name = 'beehive-runtime'\n", true},
		{"comment is not a name", "# name = 'beehive-runtime'\n[project]\nname = 'other'\n", false},
		{"wrong table", "[other]\nname = 'beehive-runtime'\n", false},
		{"invalid TOML", "[project]\nname = 'beehive-runtime'\ninvalid", false},
		{"non-string name", "[project]\nname = 123\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pkg := t.TempDir()
			runtime := filepath.Join(pkg, "beehive-runtime")
			rlm := filepath.Join(runtime, "src", "rlm")
			if err := os.MkdirAll(rlm, 0755); err != nil {
				t.Fatal(err)
			}
			for name, contents := range map[string]string{
				filepath.Join(runtime, "pyproject.toml"): tc.manifest,
				filepath.Join(rlm, "__init__.py"):        "",
				filepath.Join(rlm, "repl.py"):            "",
			} {
				if err := os.WriteFile(name, []byte(contents), 0644); err != nil {
					t.Fatal(err)
				}
			}
			got := resolveRuntimeSourceDir(pkg, nil)
			if tc.valid && got != runtime {
				t.Fatalf("got %q, want %q", got, runtime)
			}
			if !tc.valid && got != "" {
				t.Fatalf("got %q, want no runtime", got)
			}
		})
	}
}

func TestExecutablePackageDirResolvesLauncherSymlink(t *testing.T) {
	root := t.TempDir()
	payload := filepath.Join(root, "payload")
	if err := os.Mkdir(payload, 0755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(payload, "beehive")
	if err := os.WriteFile(exe, nil, 0755); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(root, "beehive")
	if err := os.Symlink(exe, launcher); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if got := executablePackageDir(launcher); got != payload {
		t.Fatalf("got %q, want %q", got, payload)
	}
}
