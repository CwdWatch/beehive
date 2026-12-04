package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/csmoke66/beehive/internal/core"
)

const authURLFileEnv = "PA_MCP_LOGIN_URL_FILE"

// WorkerMcpLoginUi is the worker-side browser-and-callback login surface.
// Workers intentionally expose no paste prompt.
type WorkerMcpLoginUi struct {
	authURLFile string
	OpenBrowser func(string) error
}

func NewWorkerMcpLoginUi() *WorkerMcpLoginUi {
	return &WorkerMcpLoginUi{authURLFile: os.Getenv(authURLFileEnv), OpenBrowser: func(url string) error { core.OpenInBrowser(url); return nil }}
}
func (ui *WorkerMcpLoginUi) OnProgress(message string) {
	fmt.Fprintf(os.Stderr, "bh-daemon: MCP login: %s\n", message)
}
func (ui *WorkerMcpLoginUi) OnAuth(url, instructions string) {
	if ui.OpenBrowser != nil {
		_ = ui.OpenBrowser(url)
	}
	fmt.Fprintf(os.Stderr, "bh-daemon: MCP login: %s — %s\n", url, instructions)
	if ui.authURLFile != "" {
		if err := os.WriteFile(ui.authURLFile, []byte(url), 0600); err != nil {
			fmt.Fprintf(os.Stderr, "bh-daemon: MCP login could not record the authorization URL at %s: %v\n", ui.authURLFile, err)
		}
	}
}
func (ui *WorkerMcpLoginUi) OnPrompt(context.Context, string, string) (string, error) {
	return "", errors.New("Login cancelled")
}
func (ui *WorkerMcpLoginUi) OnManualCodeInput() bool { return false }

// McpLoginUi and OAuthHttp are the narrow seam expected by the MCP manager.
type McpLoginUi interface {
	OnProgress(string)
	OnAuth(string, string)
	OnPrompt(context.Context, string, string) (string, error)
	OnManualCodeInput() bool
}
type OAuthHttp interface {
	Request(context.Context, any) (any, error)
}
type McpLoginManager interface{ WireBeginLogin(McpLoginUi, OAuthHttp) }

func WireWorkerMcpLogin(manager McpLoginManager, ui McpLoginUi, http OAuthHttp) {
	manager.WireBeginLogin(ui, http)
}

// WriteAuthURLFile records the auth URL atomically enough for headless drivers.
func WriteAuthURLFile(path, url string) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(url), 0600)
}
