// Package core contains Beehive session-engine functionality.
package core

import (
	"os"
	"os/exec"
	"runtime"
)

// SyncDirectory persists a completed rename on POSIX filesystems.
func SyncDirectory(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// RestrictFile applies the Unix owner-only file mode.
func RestrictFile(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	return os.Chmod(path, 0600)
}

// RestrictDirectory applies the Unix owner-only directory mode.
func RestrictDirectory(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	return os.Chmod(path, 0700)
}

// OpenBrowser launches the platform URL handler without waiting for it.
func OpenBrowser(url string) error {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		c = exec.Command("open", url)
	case "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		c = exec.Command("xdg-open", url)
	}
	return c.Start()
}
