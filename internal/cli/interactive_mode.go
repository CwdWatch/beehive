package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
)

func RunInteractiveMode() int {
	socket := DefaultDaemonSocketPath()
	cwd, e := currentDirectory()
	if e != nil {
		cwd = "."
	}
	if e = EnsureDaemonRunning(context.Background(), socket, cwd); e != nil {
		fmt.Fprintln(os.Stderr, "Error:", e)
		return 1
	}
	url := "http://127.0.0.1:7878/"
	fmt.Println(url)
	openBrowser(url)
	return 0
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
