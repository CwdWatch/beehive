package core

import (
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
)

func pathWithin(path, root string) bool {
	rel, e := filepath.Rel(root, path)
	return e == nil && (rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}
func pathsOverlap(a, b string) bool              { return pathWithin(a, b) || pathWithin(b, a) }
func SafePath(path string, project *string) bool { return safeKernelPath(path, project, false) }
func SafeExecutablePath(path string, project *string) bool {
	return safeKernelPath(path, project, true)
}
func pathsEqual(a, b string) bool { return pathWithin(a, b) && pathWithin(b, a) }
func safeKernelPath(path string, project *string, allowAncestor bool) bool {
	if project == nil || !filepath.IsAbs(path) {
		return false
	}
	pr, e := filepath.EvalSymlinks(*project)
	if e != nil {
		return false
	}
	canonical, e := filepath.EvalSymlinks(path)
	if e != nil {
		return false
	}
	roots := []string{}
	for d := pr; ; d = filepath.Dir(d) {
		if _, e := os.Stat(filepath.Join(d, ".git")); e == nil {
			roots = append(roots, d)
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	if len(roots) == 0 && filepath.Dir(pr) == pr {
		return true
	}
	if len(roots) == 0 {
		roots = []string{pr}
	}
	for _, boundary := range roots {
		if allowAncestor {
			if pathWithin(path, boundary) || pathWithin(canonical, boundary) {
				return false
			}
		} else if pathsOverlap(path, boundary) || pathsOverlap(canonical, boundary) {
			return false
		}
	}
	return true
}
func safeHomeUV(path string, project *string) bool {
	if project == nil {
		return false
	}
	home := os.Getenv("HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return false
	}
	return safeHomeUVWithHome(path, project, home, accountHome())
}
func accountHome() string {
	u, e := user.Current()
	if e != nil {
		return ""
	}
	return u.HomeDir
}
func safeHomeUVWithHome(path string, project *string, home, account string) bool {
	if project == nil || home == "" {
		return false
	}
	pr, e := filepath.EvalSymlinks(*project)
	if e != nil {
		return false
	}
	canonicalHome, e := filepath.EvalSymlinks(home)
	if e != nil {
		return false
	}
	tools := filepath.Join(home, ".local", "bin")
	canonicalTools, e := filepath.EvalSymlinks(tools)
	if e != nil {
		return false
	}
	uvName := "uv"
	if runtime.GOOS == "windows" {
		uvName = "uv.exe"
	}
	target := filepath.Join(tools, uvName)
	canonicalPath, e := filepath.EvalSymlinks(path)
	if e != nil || !filepath.IsAbs(path) || !pathsEqual(path, target) || !pathsEqual(canonicalTools, filepath.Join(canonicalHome, ".local", "bin")) || !pathsEqual(canonicalPath, filepath.Join(canonicalTools, uvName)) {
		return false
	}
	var checkout string
	for d := pr; ; d = filepath.Dir(d) {
		if _, e := os.Stat(filepath.Join(d, ".git")); e == nil {
			checkout = d
			break
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	if checkout == "" && filepath.Dir(pr) == pr {
		return true
	}
	boundary := pr
	if checkout != "" {
		boundary = checkout
	}
	homeIsAccount := false
	if account != "" {
		if ca, e := filepath.EvalSymlinks(account); e == nil {
			homeIsAccount = pathsEqual(ca, canonicalHome)
		}
	}
	return homeIsAccount && pathsEqual(boundary, canonicalHome) || !pathWithin(canonicalPath, boundary)
}
func sameEnvName(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
func SanitizePythonEnv(env map[string]string) {
	for k := range env {
		for _, name := range []string{"PYTHONPATH", "PYTHONHOME", "PYTHONUSERBASE", "PYTHONNOUSERSITE"} {
			if sameEnvName(k, name) {
				delete(env, k)
				break
			}
		}
	}
	env["PYTHONNOUSERSITE"] = "1"
}
func InheritedPythonEnv() map[string]string {
	env := map[string]string{}
	for _, entry := range os.Environ() {
		if i := strings.IndexByte(entry, '='); i >= 0 {
			env[entry[:i]] = entry[i+1:]
		}
	}
	SanitizePythonEnv(env)
	return env
}
func SanitizeUVPath(env map[string]string, project *string) {
	for k := range env {
		for _, name := range []string{"UV_PYTHON_SEARCH_PATH", "UV_PYTHON_INSTALL_DIR", "UV_PYTHON", "UV_PYTHON_PREFERENCE", "UV_MANAGED_PYTHON", "UV_NO_MANAGED_PYTHON", "UV_SYSTEM_PYTHON", "VIRTUAL_ENV", "CONDA_PREFIX"} {
			if sameEnvName(k, name) {
				delete(env, k)
				break
			}
		}
	}
	var pathKey string
	for k := range env {
		if sameEnvName(k, "PATH") {
			pathKey = k
			break
		}
	}
	parts := filepath.SplitList(env[pathKey])
	safe := []string{}
	for _, p := range parts {
		if SafePath(p, project) {
			safe = append(safe, p)
		}
	}
	delete(env, pathKey)
	if len(safe) > 0 {
		env["PATH"] = strings.Join(safe, string(os.PathListSeparator))
	}
}
