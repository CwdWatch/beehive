package cli

import (
	"os"
	"os/exec"
	"runtime"
)

// ResolveSocketPath applies the CLI flag, environment, and per-user default precedence.
func ResolveSocketPath(daemonSocket *string) string {
	return ResolveDaemonSocketPath(daemonSocket)
}

func RunInteractiveMode() int { return RunWebCommand([]string{"--open"}) }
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
