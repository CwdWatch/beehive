package core

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

type ShellConfig struct {
	Shell string
	Args  []string
}

func checkCustomShellPath(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("Custom shell path not found: %s (shellPath setting)", path)
	}
	if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0111 == 0) {
		return fmt.Errorf("Custom shell path is not executable: %s (shellPath setting)", path)
	}
	return nil
}
func GetShellConfig(custom *string) (ShellConfig, error) {
	if custom != nil {
		if err := checkCustomShellPath(*custom); err != nil {
			return ShellConfig{}, err
		}
		return ShellConfig{*custom, []string{"-c"}}, nil
	}
	if runtime.GOOS == "windows" {
		if p := findGitBash(); p != "" {
			return ShellConfig{p, []string{"-c"}}, nil
		}
	}
	if _, e := os.Stat("/bin/bash"); e == nil {
		return ShellConfig{"/bin/bash", []string{"-c"}}, nil
	}
	if p, e := exec.LookPath("bash"); e == nil {
		return ShellConfig{p, []string{"-c"}}, nil
	}
	return ShellConfig{"sh", []string{"-c"}}, nil
}
func findGitBash() string {
	for _, p := range []string{`C:\Program Files\Git\bin\bash.exe`, `C:\Program Files\Git\usr\bin\bash.exe`} {
		if _, e := os.Stat(p); e == nil {
			return p
		}
	}
	return ""
}
func DefaultKernelBashShell() *string {
	for _, p := range []string{"/bin/bash", "/bin/sh"} {
		if _, e := os.Stat(p); e == nil {
			return &p
		}
	}
	return nil
}
func ResolveKernelBashShell(custom *string) (*string, error) {
	if custom != nil && strings.TrimSpace(*custom) != "" {
		p := strings.TrimSpace(*custom)
		if !filepath.IsAbs(p) {
			return nil, fmt.Errorf("Custom shell path must be absolute: %s (shellPath setting)", p)
		}
		if e := checkCustomShellPath(p); e != nil {
			return nil, e
		}
		return &p, nil
	}
	return DefaultKernelBashShell(), nil
}
