package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func expandKernelHome(path string) string {
	if path == "~" {
		return userHomeDir()
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(userHomeDir(), path[2:])
	}
	return path
}
func userHomeDir() string {
	h, e := os.UserHomeDir()
	if e != nil || h == "" {
		return "/"
	}
	return h
}
func KernelVenvDir() string {
	if d := os.Getenv("BEEHIVE_KERNEL_VENV"); d != "" {
		return expandKernelHome(d)
	}
	return filepath.Join(userHomeDir(), ".beehive", "kernel-venv")
}
func xdgKernelVenvDir() string {
	d := os.Getenv("XDG_DATA_HOME")
	if d == "" {
		d = filepath.Join(userHomeDir(), ".local", "share")
	} else {
		d = expandKernelHome(d)
	}
	return filepath.Join(d, "beehive", "kernel-venv")
}
func ResolveWritableKernelVenvDir() (string, error) {
	primary := KernelVenvDir()
	if os.MkdirAll(filepath.Dir(primary), 0700) == nil {
		return primary, nil
	}
	if os.Getenv("BEEHIVE_KERNEL_VENV") != "" {
		return "", fmt.Errorf("couldn't create kernel venv parent directories for %s", primary)
	}
	fallback := xdgKernelVenvDir()
	if e := os.MkdirAll(filepath.Dir(fallback), 0700); e != nil {
		return "", fmt.Errorf("couldn't create kernel venv directory at %s or %s; set BEEHIVE_KERNEL_PYTHON to a python with a current beehive-runtime installed", primary, fallback)
	}
	return fallback, nil
}
func KernelVenvPython(venv string) string { return filepath.Join(venv, "bin", "python") }
