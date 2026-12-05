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

func TestGistOutcomeUsesViewerURLOverride(t *testing.T) {
	dir := t.TempDir()
	stub := filepath.Join(dir, "gh")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nprintf '%s\\n' 'https://gist.github.com/user/abc123'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("BEEHIVE_SHARE_VIEWER_URL", "https://viewer.example/session/")
	got, err := gistOutcome(context.Background(), "upload.html")
	if err != nil {
		t.Fatal(err)
	}
	if got.PreviewURL != "https://viewer.example/session/#abc123" {
		t.Fatalf("preview URL = %q", got.PreviewURL)
	}
}

func TestProbeGhAuthDistinguishesSpawnAndAuthStatus(t *testing.T) {
	dir := t.TempDir()
	stub := filepath.Join(dir, "gh")
	t.Setenv("PATH", dir)
	if got := probeGhAuth(context.Background()); got != ghAuthNotInstalled {
		t.Fatalf("missing gh status = %v, want not installed", got)
	}
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := probeGhAuth(context.Background()); got != ghAuthNotLoggedIn {
		t.Fatalf("failed auth status = %v, want not logged in", got)
	}
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := probeGhAuth(context.Background()); got != ghAuthOK {
		t.Fatalf("successful auth status = %v, want ok", got)
	}
}
