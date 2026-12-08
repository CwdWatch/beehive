package core

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBootstrapFailureDoesNotReportReady(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("PATH", root)
	var messages []string
	options := EnsureKernelPythonOptions{OnProgress: func(message string) {
		messages = append(messages, message)
	}}
	_, err := ensureKernelVenv(options, nil, filepath.Join(root, "venv"), root)
	if err == nil {
		t.Fatal("expected bootstrap failure without uv")
	}
	for _, message := range messages {
		if message == "✓ ready" {
			t.Fatalf("reported ready after bootstrap failure: %v", messages)
		}
	}
}

func TestRuntimeHashIncludesSymlinkedDirectories(t *testing.T) {
	root := t.TempDir()
	rlm := filepath.Join(root, "src", "rlm")
	if err := os.MkdirAll(rlm, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pyproject.toml"), []byte("[project]"), 0600); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	file := filepath.Join(target, "machine.py")
	if err := os.WriteFile(file, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(rlm, "linked")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	before, err := HashRuntimeSource(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	after, err := HashRuntimeSource(root)
	if err != nil {
		t.Fatal(err)
	}
	if before == after {
		t.Fatal("runtime hash did not change after a symlinked source changed")
	}
}

func TestDisplacesInstallMatchesImportOrDistributionIdentity(t *testing.T) {
	root := t.TempDir()
	project := func(dir, importName, distribution string) BootstrapPythonSkill {
		t.Helper()
		path := filepath.Join(root, dir)
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(path, "pyproject.toml")
		if err := os.WriteFile(file, []byte("[project]\nname = \""+distribution+"\"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return BootstrapPythonSkill{ImportName: importName, PackagePath: path, PyprojectPath: file}
	}
	sameImportOld := project("old-import", "shared_import", "alpha")
	sameImportNew := project("new-import", "shared_import", "beta")
	sameProjectOld := project("old-project", "old_import", "Example_Pkg")
	sameProjectNew := project("new-project", "new_import", "example-pkg")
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

func TestRunBootstrapCommandInheritsOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell script")
	}
	script := filepath.Join(t.TempDir(), "uv")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf bootstrap-out\nprintf bootstrap-err >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	stdoutReader, stdoutWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderrReader, stderrWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previousStdout, previousStderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = stdoutWriter, stderrWriter
	defer func() { os.Stdout, os.Stderr = previousStdout, previousStderr }()
	if err := runBootstrapCommand(UvCommand{Executable: script}, nil); err != nil {
		t.Fatal(err)
	}
	if err := stdoutWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := stderrWriter.Close(); err != nil {
		t.Fatal(err)
	}
	stdout, err := io.ReadAll(stdoutReader)
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := io.ReadAll(stderrReader)
	if err != nil {
		t.Fatal(err)
	}
	if string(stdout) != "bootstrap-out" || string(stderr) != "bootstrap-err" {
		t.Fatalf("bootstrap output = %q / %q", stdout, stderr)
	}
}

func TestMissingManagedExtraDoesNotRebuildKernel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX executable")
	}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("PATH", root)
	venv := filepath.Join(root, "venv")
	python := KernelVenvPython(venv)
	if err := os.MkdirAll(filepath.Dir(python), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(python, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	source, err := RequireRuntimeSourceDir()
	if err != nil {
		t.Fatal(err)
	}
	identity, err := HashRuntimeSource(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteBootstrapVersion(venv, identity, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureKernelVenv(EnsureKernelPythonOptions{}, nil, venv, root); err == nil {
		t.Fatal("managed kernel reported ready with missing default packages")
	}
	if _, err := os.Stat(python); err != nil {
		t.Fatalf("failed repair removed the existing kernel: %v", err)
	}
}
