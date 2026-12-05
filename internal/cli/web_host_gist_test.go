package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/web"
)

func TestGistOutcome(t *testing.T) {
	dir := t.TempDir()
	stub := filepath.Join(dir, "gh")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nprintf '%s\\n' 'https://gist.github.com/user/abc123'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	got, err := gistOutcome(context.Background(), "upload.html")
	if err != nil {
		t.Fatal(err)
	}
	want := web.ShareLinks{GistURL: "https://gist.github.com/user/abc123", PreviewURL: "https://pi.dev/session/#abc123"}
	if got != want {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestGistOutcomeFailureUsesStderr(t *testing.T) {
	dir := t.TempDir()
	stub := filepath.Join(dir, "gh")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\necho 'upload denied' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := gistOutcome(context.Background(), "upload.html")
	if err == nil || err.Error() != "upload denied" {
		t.Fatalf("got error %v", err)
	}
}

func TestGistOutcomeRejectsTrailingSlash(t *testing.T) {
	dir := t.TempDir()
	stub := filepath.Join(dir, "gh")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\necho 'https://gist.github.com/user/'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := gistOutcome(context.Background(), "upload.html")
	if err == nil || err.Error() != "Failed to parse gist ID from gh output" {
		t.Fatalf("got error %v", err)
	}
}
