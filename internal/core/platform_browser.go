package core

import (
	"os/exec"
	"runtime"
)

// OpenInBrowser requests that the platform URL handler open url.
func OpenInBrowser(url string) {
	program := "xdg-open"
	if runtime.GOOS == "darwin" {
		program = "open"
	}
	cmd := exec.Command(program, url)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	_ = cmd.Start()
}
