package core

import (
	"fmt"
	"os"
	"path/filepath"
)

const uvInstallCommand = "curl -LsSf https://astral.sh/uv/install.sh | sh"

func EnsureUV(project *string) (string, error) {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !SafeExecutablePath(dir, project) {
			continue
		}
		p := filepath.Join(dir, "uv")
		if SafeExecutablePath(p, project) {
			if st, e := os.Stat(p); e == nil && st.Mode().IsRegular() && st.Mode().Perm()&0111 != 0 {
				return p, nil
			}
		}
	}
	p := filepath.Join(userHomeDir(), ".local", "bin", "uv")
	if SafeExecutablePath(p, project) || safeHomeUV(p, project) {
		if st, e := os.Stat(p); e == nil && st.Mode().IsRegular() && st.Mode().Perm()&0111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("uv is required to set up the Python kernel. Install uv yourself: %s", uvInstallCommand)
}
func safeHomeUV(path string, project *string) bool {
	if project == nil {
		return false
	}
	home, e := os.UserHomeDir()
	if e != nil {
		return false
	}
	canonicalHome, e := filepath.EvalSymlinks(home)
	if e != nil {
		return false
	}
	canonicalPath, e := filepath.EvalSymlinks(path)
	if e != nil {
		return false
	}
	pr, e := filepath.EvalSymlinks(*project)
	if e != nil {
		return false
	}
	boundary := pr
	for d := pr; d != "/"; d = filepath.Dir(d) {
		if _, e := os.Stat(filepath.Join(d, ".git")); e == nil {
			boundary = d
			break
		}
	}
	return pathWithin(canonicalHome, boundary) || !pathWithin(canonicalPath, boundary)
}
