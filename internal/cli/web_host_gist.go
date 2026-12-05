package cli

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/csmoke66/beehive/internal/web"
)

type ghAuthStatus uint8

const (
	ghAuthOK ghAuthStatus = iota
	ghAuthNotLoggedIn
	ghAuthNotInstalled
)

// probeGhAuth distinguishes an absent GitHub CLI from an installed CLI that is
// not authenticated. A non-zero auth status is treated as not logged in.
func probeGhAuth(ctx context.Context) ghAuthStatus {
	if _, err := exec.LookPath("gh"); err != nil {
		return ghAuthNotInstalled
	}
	if err := exec.CommandContext(ctx, "gh", "auth", "status").Run(); err != nil {
		return ghAuthNotLoggedIn
	}
	return ghAuthOK
}

// gistOutcome creates a private gist and converts gh's URL output to the
// exported gist and viewer links.
func gistOutcome(ctx context.Context, file string) (web.ShareLinks, error) {
	cmd := exec.CommandContext(ctx, "gh", "gist", "create", "--public=false", file)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = "Unknown error"
		}
		return web.ShareLinks{}, fmt.Errorf("%s", message)
	}
	gistURL := strings.TrimSpace(string(output))
	id := gistURL
	if slash := strings.LastIndex(id, "/"); slash >= 0 {
		id = id[slash+1:]
	}
	if id == "" {
		return web.ShareLinks{}, fmt.Errorf("Failed to parse gist ID from gh output")
	}
	return web.ShareLinks{GistURL: gistURL, PreviewURL: "https://pi.dev/session/#" + id}, nil
}
