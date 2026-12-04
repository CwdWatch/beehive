package core

import (
	"os"
	"path/filepath"
	"strings"
)

func pathWithin(path, root string) bool {
	rel, e := filepath.Rel(root, path)
	return e == nil && (rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}
func SafePath(path string, project *string) bool { return safeKernelPath(path, project, false) }
func SafeExecutablePath(path string, project *string) bool {
	return safeKernelPath(path, project, true)
}
func safeKernelPath(path string, project *string, ancestor bool) bool {
	if project == nil || !filepath.IsAbs(path) {
		return false
	}
	pr, e := filepath.EvalSymlinks(*project)
	if e != nil {
		return false
	}
	p, e := filepath.EvalSymlinks(path)
	if e != nil {
		return false
	}
	boundaries := []string{}
	for d := pr; ; d = filepath.Dir(d) {
		if _, e := os.Stat(filepath.Join(d, ".git")); e == nil {
			boundaries = append(boundaries, d)
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	if len(boundaries) == 0 {
		boundaries = []string{pr}
	}
	for _, b := range boundaries {
		if ancestor {
			if pathWithin(path, b) || pathWithin(p, b) {
				return false
			}
		} else if pathWithin(path, b) || pathWithin(b, path) || pathWithin(p, b) || pathWithin(b, p) {
			return false
		}
	}
	return true
}
func SanitizePythonEnv(env map[string]string) {
	for _, k := range []string{"PYTHONPATH", "PYTHONHOME", "PYTHONUSERBASE", "PYTHONNOUSERSITE"} {
		delete(env, k)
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
	for _, k := range []string{"UV_PYTHON_SEARCH_PATH", "UV_PYTHON_INSTALL_DIR", "UV_PYTHON", "UV_PYTHON_PREFERENCE", "UV_MANAGED_PYTHON", "UV_NO_MANAGED_PYTHON", "UV_SYSTEM_PYTHON", "VIRTUAL_ENV", "CONDA_PREFIX"} {
		delete(env, k)
	}
	parts := filepath.SplitList(env["PATH"])
	safe := []string{}
	for _, p := range parts {
		if SafePath(p, project) {
			safe = append(safe, p)
		}
	}
	if len(safe) > 0 {
		env["PATH"] = strings.Join(safe, string(os.PathListSeparator))
	} else {
		delete(env, "PATH")
	}
}
