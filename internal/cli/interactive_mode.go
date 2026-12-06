package cli

import (
	"net"
	"os"
	"os/exec"
	"runtime"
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
	if options.DaemonSocket != nil || options.Session.CwdFromFlag {
		// An existing listener on the default port may serve another daemon or cwd.
		var port uint16
		args.port = &port
	}
	return args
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
