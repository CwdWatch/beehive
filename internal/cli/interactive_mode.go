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
	if options.Session.ContinueRecent && options.Session.Resume == nil && options.Session.Fork == nil && !options.Session.NoSession {
		args.continueSession = continueSessionFragment(&options)
	}
	args.showSessionPicker = !options.Session.NoSession && options.Session.Resume == nil && options.Session.Fork == nil && args.continueSession == "" &&
		(options.Session.ResumeBare || (options.AgentsViewRequested && core.CreateSettingsManager(options.Config.Cwd, options.Config.AgentDir).GetOnboardingShown()))
	if args.showSessionPicker {
		args.pickerSessionDir = options.Session.SessionDir
		if args.pickerSessionDir == nil {
			args.pickerSessionDir = options.Config.SessionDir
		}
		if args.pickerSessionDir != nil {
			dir := ExpandTildePath(*args.pickerSessionDir)
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(options.Config.Cwd, dir)
			}
			args.pickerSessionDir = &dir
		}
	}
	config := options.Config
	overrides := options.InitialMessage != nil || config.Provider != nil || config.Model != nil || config.Thinking != nil || config.Models != nil ||
		config.SystemPrompt != nil || len(config.AppendSystemPrompt) > 0 || len(config.Skills) > 0 || len(config.PromptTemplates) > 0
	savedSelection := args.showSessionPicker || args.continueSession != ""
	if options.Session.NoSession || options.Session.Fork != nil || options.Session.Resume != nil || overrides || (savedSelection && options.Session.CwdFromFlag) {
		args.startup = &options
	}
	if args.startup != nil || args.showSessionPicker || args.continueSession != "" || options.DaemonSocket != nil || options.Session.CwdFromFlag || os.Getenv(EnvDaemonSocket) != "" {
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
	return "#/sessions?" + (url.Values{"continue": {header.ID}, "path": {file}, "cwd": {cwd}, "sessionDir": {filepath.Dir(file)}}).Encode()
}

func startInteractiveSession(socket string, options *RunOptions) (string, error) {
	cwd, sessionDir := options.Config.Cwd, replacementSessionDir(options)
	var path, liveSelector string
	if options.Session.Fork != nil {
		selected, err := selectHeadlessSession(options)
		if err != nil {
			return "", err
		}
		source := selected.path
		if !filepath.IsAbs(source) {
			source = filepath.Join(cwd, source)
		}
		fork, err := core.ForkFrom(source, cwd, sessionDir)
		if err != nil {
			return "", err
		}
		file := fork.GetSessionFile()
		if file == nil {
			return "", errors.New("fork did not report a saved session path")
		}
		path = *file
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
	} else if options.Session.Resume != nil {
		selector := *options.Session.Resume
		selected, err := core.ResolveSessionPath(ExpandTildePath(selector), cwd, sessionDir)
		if err != nil {
			var selection *core.SessionSelectorError
			if !errors.As(err, &selection) || selection.Kind != "NotFound" {
				return "", renderSessionSelectorError(err)
			}
			liveSelector = selector
		} else {
			path = selected.Path
			if !filepath.IsAbs(path) {
				path = filepath.Join(cwd, path)
			}
			cwd, err = storedSessionCWD(path, cwd, options.Session.CwdFromFlag)
			if err != nil {
				return "", err
			}
		}
	}
	client, err := ConnectDaemonClient(socket)
	if err != nil {
		return "", err
	}
	defer client.Close()
	var active string
	if liveSelector != "" {
		active, err = resolveLiveSessionSelector(client, liveSelector)
	} else {
		active, err = createInteractiveSession(client, options.Config, cwd, sessionDir, path)
	}
	if err != nil {
		return "", err
	}
	if options.InitialMessage != nil {
		prompt := interactivePrompt(options)
		prompt["activeSessionId"] = active
		if _, err := daemonRequest(client, prompt); err != nil {
			return "", fmt.Errorf("send initial prompt: %w", err)
		}
	}
	return active, nil
}

func interactivePrompt(options *RunOptions) map[string]any {
	if options.InitialMessage == nil {
		return nil
	}
	images := make([]map[string]string, 0, len(options.InitialImages))
	for _, raw := range options.InitialImages {
		if image, ok := raw.(ImageContent); ok {
			images = append(images, map[string]string{"type": "image", "data": image.Data, "mimeType": image.MimeType})
		}
	}
	return map[string]any{"type": "prompt", "message": *options.InitialMessage, "images": images}
}

func interactiveCreateConfig(config RuntimeConfig, cwd, sessionDir string) map[string]any {
	fields := map[string]any{"cwd": cwd, "sessionDir": sessionDir, "executionMode": "interactive"}
	for key, value := range map[string]*string{"provider": config.Provider, "model": config.Model, "thinking": config.Thinking, "systemPrompt": config.SystemPrompt} {
		if value != nil {
			fields[key] = *value
		}
	}
	if config.Models != nil {
		fields["models"] = append([]string{}, (*config.Models)...)
	}
	for key, values := range map[string][]string{
		"appendSystemPrompt": config.AppendSystemPrompt,
		"skills":             config.Skills,
		"promptTemplates":    config.PromptTemplates,
	} {
		if len(values) != 0 {
			fields[key] = values
		}
	}
	return fields
}

func createInteractiveSession(client *DaemonClient, config RuntimeConfig, cwd, sessionDir, path string) (string, error) {
	command := map[string]any{"type": "create", "config": interactiveCreateConfig(config, cwd, sessionDir)}
	if path != "" {
		command["sessionPath"] = path
	}
	raw, err := client.Request(command)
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
		return "", errors.New("daemon refused to open the interactive session")
	}
	var data struct{ ActiveSessionID string }
	if err := json.Unmarshal(response.Data, &data); err != nil {
		return "", err
	}
	if data.ActiveSessionID == "" {
		return "", errors.New("daemon did not report the interactive session ID")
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
