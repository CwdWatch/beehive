package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
)

func RunInteractiveMode() int { return runWeb([]string{"--open"}) }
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
