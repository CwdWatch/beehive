package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/telemetry"
	"github.com/csmoke66/beehive/internal/web"
)

const webDefaultPort = 7878

type webCommandArgs struct {
	host              net.IP
	port              *uint16
	open              bool
	daemonSocket      *string
	cwd               *string
	startup           *RunOptions
	continueSession   string
	showSessionPicker bool
	pickerSessionDir  *string
}

func parseWebCommandArgs(args []string) (webCommandArgs, error) {
	parsed := webCommandArgs{host: net.IPv4(127, 0, 0, 1)}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		value := func() (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", arg)
			}
			i++
			return args[i], nil
		}
		switch arg {
		case "--open":
			parsed.open = true
		case "--port":
			text, err := value()
			if err != nil {
				return parsed, err
			}
			n, err := strconv.ParseUint(strings.TrimPrefix(text, "+"), 10, 16)
			if err != nil {
				reason := "invalid digit found in string"
				if text == "" {
					reason = "cannot parse integer from empty string"
				} else if errors.Is(err, strconv.ErrRange) {
					reason = "number too large to fit in target type"
				}
				return parsed, fmt.Errorf("--port expects a number: %s", reason)
			}
			port := uint16(n)
			parsed.port = &port
		case "--host":
			text, err := value()
			if err != nil {
				return parsed, err
			}
			host := net.ParseIP(text)
			if host == nil {
				return parsed, fmt.Errorf("--host expects an IP address: invalid IP address syntax")
			}
			parsed.host = host
		case "--daemon-socket":
			text, err := value()
			if err != nil {
				return parsed, err
			}
			parsed.daemonSocket = &text
		case "--cwd":
			text, err := value()
			if err != nil {
				return parsed, err
			}
			parsed.cwd = &text
		default:
			return parsed, fmt.Errorf("Unknown web option: %s", arg)
		}
	}
	return parsed, nil
}

func resolveWebCommandPort(args webCommandArgs, cwd, agentDir string) uint16 {
	if args.port != nil {
		return *args.port
	}
	if configured := core.CreateSettingsManager(cwd, agentDir).GetWebServerPort(); configured != nil {
		return *configured
	}
	return webDefaultPort
}

func webAllowedHosts(addr net.Addr) []string {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok {
		return nil
	}
	port := strconv.Itoa(tcp.Port)
	ip := tcp.IP.String()
	hosts := []string{net.JoinHostPort(ip, port)}
	if tcp.IP.IsLoopback() {
		hosts = append(hosts, "localhost:"+port, "127.0.0.1:"+port, "[::1]:"+port)
	}
	return hosts
}

func webToken(agentDir string) (string, error) {
	path := filepath.Join(agentDir, "web-token")
	if data, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(data)) != "" {
		return strings.TrimSpace(string(data)), nil
	}
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80
	token := hex.EncodeToString(bytes[:])
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		return "", err
	}
	temp := path + ".tmp"
	file, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	if _, err = file.WriteString(token); err != nil {
		file.Close()
		os.Remove(temp)
		return "", err
	}
	if err = file.Close(); err != nil {
		os.Remove(temp)
		return "", err
	}
	if err = os.Chmod(temp, 0o600); err != nil {
		os.Remove(temp)
		return "", err
	}
	if err = os.Rename(temp, path); err != nil {
		os.Remove(temp)
		return "", err
	}
	return token, nil
}

func serveWebOn(listener net.Listener, socketPath, cwd, token string, launch json.RawMessage) error {
	host := NewCliWebHost(cwd, GetAgentDir())
	return web.Serve(listener, web.WebOptions{Version: Version, SocketPath: socketPath, AgentDir: GetAgentDir(), Cwd: cwd, Token: token, AllowedHosts: webAllowedHosts(listener.Addr()), InitialLaunch: launch}, host)
}

func serveWebForDaemon(socketPath string, port uint16) {
	agentDir := GetAgentDir()
	serve := func() error {
		token, err := webToken(agentDir)
		if err != nil {
			return err
		}
		listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))))
		if err != nil {
			return fmt.Errorf("port %d is in use: %w", port, err)
		}
		home, err := os.UserHomeDir()
		if err != nil {
			home = "/"
		}
		return serveWebOn(listener, socketPath, home, token, nil)
	}
	if err := serve(); err != nil {
		fmt.Fprintf(os.Stderr, "beehive: web UI not served: %v\n", err)
	}
}

func runWebCommandWith(args webCommandArgs) error {
	cwd := ""
	if args.cwd != nil {
		cwd = *args.cwd
	} else {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			return err
		}
	}
	socket := ResolveDaemonSocketPath(args.daemonSocket)
	if err := EnsureDaemonRunning(context.Background(), socket, cwd); err != nil {
		return err
	}
	token, err := webToken(GetAgentDir())
	if err != nil {
		return err
	}
	port := resolveWebCommandPort(args, cwd, GetAgentDir())
	listener, err := net.Listen("tcp", net.JoinHostPort(args.host.String(), strconv.Itoa(int(port))))
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) && args.host.IsLoopback() && strings.Contains(strings.ToLower(err.Error()), "address already in use") {
			url := fmt.Sprintf("http://127.0.0.1:%d/?token=%s", port, token)
			fmt.Printf("Beehive web UI (served by the daemon): %s\n", url)
			trackWebStarted(cwd, args.open)
			if args.open {
				openBrowser(url)
			}
			return nil
		}
		return fmt.Errorf("could not listen on port %d: %w", port, err)
	}
	defer listener.Close()
	browserURL := fmt.Sprintf("http://%s/?token=%s", listener.Addr().String(), token) + args.continueSession
	if args.showSessionPicker {
		picker := url.Values{"picker": {"1"}}
		if args.pickerSessionDir != nil {
			picker.Set("sessionDir", *args.pickerSessionDir)
		}
		browserURL += "#/sessions?" + picker.Encode()
	}
	var launch json.RawMessage
	if args.startup != nil && (args.startup.Session.NoSession || args.continueSession != "" || args.showSessionPicker) {
		options := args.startup
		if options.Session.NoSession && (options.Session.Resume != nil || options.Session.Fork != nil) {
			return errors.New("interactive --no-session cannot reopen or fork a saved session")
		}
		config := interactiveCreateConfig(options.Config, cwd, replacementSessionDir(options))
		if !options.Session.NoSession && !options.Session.CwdFromFlag {
			// Let saved-session selection supply the transcript's working directory.
			delete(config, "cwd")
		}
		launch, err = json.Marshal(map[string]any{
			"config": config,
			"prompt": interactivePrompt(options),
		})
		if err != nil {
			return err
		}
		if args.continueSession != "" || args.showSessionPicker {
			browserURL += "&launch=1"
		} else {
			browserURL += "#/initial-launch"
		}
	} else if args.startup != nil {
		active, err := startInteractiveSession(socket, args.startup)
		if err != nil {
			return err
		}
		browserURL += "#/session/" + url.PathEscape(active)
	}
	fmt.Printf("Beehive web UI: %s\nPress Ctrl+C to stop.\n", browserURL)
	trackWebStarted(cwd, args.open)
	if args.open {
		openBrowser(browserURL)
	}
	return serveWebOn(listener, socket, cwd, token, launch)
}

// RunWebCommand executes the web command and returns its process exit code.
func RunWebCommand(args []string) int {
	parsed, err := parseWebCommandArgs(args)
	if err == nil {
		err = runWebCommandWith(parsed)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	return 0
}

func trackWebStarted(cwd string, openBrowser bool) {
	dir := GetAgentDir()
	go func() {
		settings := core.CreateSettingsManager(cwd, dir)
		if TelemetryDisabled(settings) {
			return
		}
		client := core.CliBridgeWebTelemetryClient(cwd, dir)
		properties := telemetry.BaseProperties("interactive")
		properties.Set("open_browser", openBrowser)
		client.Track("web ui started", properties)
		_ = client.Shutdown(context.Background())
	}()
}
