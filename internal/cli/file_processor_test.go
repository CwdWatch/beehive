package cli

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestProcessFileArgumentsDirectoryDiagnostic(t *testing.T) {
	cwd := t.TempDir()
	// Rust skips paths with zero metadata length, including empty directories on
	// some filesystems. A child gives this directory a nonzero length.
	if err := os.WriteFile(filepath.Join(cwd, "child"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(cwd)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() == 0 {
		t.Fatal("directory fixture has zero metadata length")
	}
	_, err = ProcessFileArguments([]string{cwd}, cwd, true)
	want := fmt.Sprintf("Error: Could not read file %s: Is a directory (os error %d)", cwd, syscall.EISDIR)
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
}

func TestProcessFileArgumentsResolvesRelativeTextPaths(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "notes.md"), []byte("the content"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ProcessFileArguments([]string{"notes.md"}, cwd, true)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cwd, "notes.md")
	if want := fmt.Sprintf("<file name=\"%s\">\nthe content\n</file>\n", path); got.Text != want {
		t.Fatalf("file text = %q, want %q", got.Text, want)
	}
	if len(got.Images) != 0 {
		t.Fatalf("text file produced images: %#v", got.Images)
	}
}

func TestProcessFileArgumentsSniffsAndEncodesImages(t *testing.T) {
	cwd := t.TempDir()
	payload := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3, 4}
	path := filepath.Join(cwd, "renamed.bin")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ProcessFileArguments([]string{path}, cwd, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Images) != 1 || got.Images[0].MimeType != "image/png" || got.Images[0].Data != base64.StdEncoding.EncodeToString(payload) {
		t.Fatalf("unexpected image attachment: %#v", got.Images)
	}
	if !strings.Contains(got.Text, fmt.Sprintf("<file name=\"%s\"></file>\n", path)) {
		t.Fatalf("missing image file marker: %q", got.Text)
	}
}

func TestProcessFileArgumentsLossyUTF8MatchesRust(t *testing.T) {
	cwd := t.TempDir()
	path := filepath.Join(cwd, "invalid.txt")
	if err := os.WriteFile(path, []byte{'A', 0xff, 0xfe, 'B', 0xe2, 0x82, 'C', 0xe2, 0x82}, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ProcessFileArguments([]string{path}, cwd, true)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("<file name=\"%s\">\nA��B�C�\n</file>\n", path)
	if got.Text != want {
		t.Fatalf("file text = %q, want %q", got.Text, want)
	}
}
