package core

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/pelletier/go-toml/v2"
)

func PackageDir() string {
	if p := os.Getenv("BEEHIVE_PACKAGE_DIR"); p != "" {
		return expandKernelHome(p)
	}
	exe, e := os.Executable()
	if e != nil {
		return "."
	}
	return executablePackageDir(exe)
}
func executablePackageDir(exe string) string {
	if info, err := os.Lstat(exe); err == nil && info.Mode()&os.ModeSymlink != 0 {
		resolved, err := filepath.EvalSymlinks(exe)
		if err != nil {
			return "."
		}
		exe = resolved
	}
	return filepath.Dir(exe)
}
func resolveRuntimeSourceDir(pkg string, checkout *string) string {
	candidates := []string{filepath.Join(pkg, "beehive-runtime"), filepath.Join(pkg, "dist", "beehive-runtime")}
	if checkout != nil {
		candidates = append(candidates, filepath.Join(*checkout, "beehive-runtime"))
	}
	for _, c := range candidates {
		abs, e := filepath.Abs(c)
		if e != nil {
			continue
		}
		real, e := filepath.EvalSymlinks(abs)
		if e != nil {
			continue
		}
		valid := true
		for _, rel := range []string{"pyproject.toml", "src/rlm/__init__.py", "src/rlm/repl.py"} {
			st, e := os.Stat(filepath.Join(real, rel))
			if e != nil || !st.Mode().IsRegular() {
				valid = false
				break
			}
		}
		b, e := os.ReadFile(filepath.Join(real, "pyproject.toml"))
		if !valid || e != nil {
			continue
		}
		var manifest map[string]any
		if toml.Unmarshal(b, &manifest) != nil {
			continue
		}
		project, ok := manifest["project"].(map[string]any)
		if ok && project["name"] == "beehive-runtime" {
			return real
		}
	}
	return ""
}
func PackagedRuntimeDir() string { return resolveRuntimeSourceDir(PackageDir(), nil) }
func RequireRuntimeSourceDir() (string, error) {
	checkout := os.Getenv("BEEHIVE_SOURCE_CHECKOUT")
	var cp *string
	if checkout != "" {
		cp = &checkout
	}
	if p := resolveRuntimeSourceDir(PackageDir(), cp); p != "" {
		return p, nil
	}
	return "", fmt.Errorf("Beehive requires a local beehive-runtime directory containing its pyproject.toml and src/rlm sources; reinstall Beehive with the runtime beside the binary, or set BEEHIVE_PACKAGE_DIR to the complete trusted package directory. The runtime will not be downloaded from a package index.")
}
func CollectPythonFiles(dir string, files *[]string) error {
	entries, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	for _, entry := range entries {
		p := filepath.Join(dir, entry.Name())
		info, statErr := os.Stat(p)
		if statErr == nil && info.IsDir() {
			if e = CollectPythonFiles(p, files); e != nil {
				return e
			}
		} else if filepath.Ext(p) == ".py" {
			*files = append(*files, p)
		}
	}
	return nil
}
func collectPackageFiles(dir string, files *[]string) error {
	entries, e := os.ReadDir(dir)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	for _, entry := range entries {
		p := filepath.Join(dir, entry.Name())
		info, statErr := os.Stat(p)
		if statErr == nil && info.IsDir() {
			if e = collectPackageFiles(p, files); e != nil {
				return e
			}
		} else {
			*files = append(*files, p)
		}
	}
	return nil
}
func HashRuntimeSource(source string) (string, error) {
	rlm := filepath.Join(source, "src", "rlm")
	files := []string{filepath.Join(source, "pyproject.toml")}
	if e := CollectPythonFiles(rlm, &files); e != nil {
		return "", e
	}
	plugin := filepath.Join(source, "src", "beehive_plugin")
	if _, e := os.Stat(plugin); e == nil {
		if e = CollectPythonFiles(plugin, &files); e != nil {
			return "", e
		}
	}
	if e := collectPackageFiles(filepath.Join(rlm, "machines"), &files); e != nil {
		return "", e
	}
	sort.Strings(files)
	h := sha256.New()
	for _, p := range files {
		rel, e := filepath.Rel(source, p)
		if e != nil {
			return "", e
		}
		data, e := os.ReadFile(p)
		if e != nil {
			return "", e
		}
		h.Write([]byte(filepath.ToSlash(rel)))
		h.Write([]byte{0})
		h.Write(data)
		h.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}
