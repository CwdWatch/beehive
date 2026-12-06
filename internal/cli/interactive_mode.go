package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// ResolveSocketPath applies the CLI flag, environment, and per-user default precedence.
func ResolveSocketPath(daemonSocket *string) string {
	return ResolveDaemonSocketPath(daemonSocket)
}

func interactiveWebOptions(options RunOptions) webCommandArgs {
	args := webCommandArgs{host: net.IPv4(127, 0, 0, 1), open: true, daemonSocket: options.DaemonSocket}
	if options.Config.Cwd != "" {
		args.cwd = &options.Config.Cwd
	}
	if options.Session.Resume != nil {
		args.resume = &options
	} else if options.Session.ContinueRecent && !options.Session.NoSession {
		args.continueSession = continueSessionFragment(&options)
	}
	if args.resume != nil || args.continueSession != "" || options.DaemonSocket != nil || options.Session.CwdFromFlag || os.Getenv(EnvDaemonSocket) != "" {
		// An existing listener on the default port may serve another daemon or cwd.
		var port uint16
		args.port = &port
	}
	return args
}
func continueSessionFragment(options *RunOptions) string {
	cwd := options.Config.Cwd
	if !core.CreateSettingsManager(cwd, options.Config.AgentDir).GetOnboardingShown() {
		return ""
	}
	path := core.FindMostRecentSessionForCWD(replacementSessionDir(options), cwd)
	if path == nil {
		return ""
	}
	file, err := filepath.Abs(*path)
	if err != nil {
		return ""
	}
	header, ok := core.ReadSessionHeader(file)
	if !ok {
		return ""
	}
	return "#/sessions?" + (url.Values{"continue": {header.ID}, "path": {file}, "cwd": {cwd}}).Encode()
}

func resumeInteractiveSession(socket string, options *RunOptions) (string, error) {
	selector := *options.Session.Resume
	cwd := options.Config.Cwd
	sessionDir := replacementSessionDir(options)
	selected, err := core.ResolveSessionPath(ExpandTildePath(selector), cwd, sessionDir)
	if err != nil {
		var selection *core.SessionSelectorError
		if !errors.As(err, &selection) || selection.Kind != "NotFound" {
			return "", renderSessionSelectorError(err)
		}
	}
	client, connectErr := ConnectDaemonClient(socket)
	if connectErr != nil {
		return "", connectErr
	}
	defer client.Close()
	if err != nil {
		return resolveLiveSessionSelector(client, selector)
	}
	path := selected.Path
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	cwd, err = storedSessionCWD(path, cwd, options.Session.CwdFromFlag)
	if err != nil {
		return "", err
	}
	raw, err := client.Request(map[string]any{
		"type": "create", "sessionPath": path,
		"config": map[string]any{"cwd": cwd, "sessionDir": sessionDir, "executionMode": "interactive"},
	})
	if err != nil {
		return "", err
	}
	var response types.DaemonResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return "", err
	}
	if !response.Success {
		if info := response.ErrorInfo; info != nil && info.Code == "session_already_active" && info.ActiveSessionID != nil && *info.ActiveSessionID != "" {
			return *info.ActiveSessionID, nil
		}
		if response.Error != nil {
			return "", errors.New(*response.Error)
		}
		return "", fmt.Errorf("daemon refused to resume session %q", selector)
	}
	var data struct{ ActiveSessionID string }
	if err := json.Unmarshal(response.Data, &data); err != nil {
		return "", err
	}
	if data.ActiveSessionID == "" {
		return "", errors.New("daemon did not report the resumed session ID")
	}
	return data.ActiveSessionID, nil
}

func openBrowser(url string) {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		c = exec.Command("open", url)
	case "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		c = exec.Command("xdg-open", url)
	}
	_ = c.Start()
}
func currentDirectory() (string, error) { return os.Getwd() }
