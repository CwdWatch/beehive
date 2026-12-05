package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const NetworkTimeoutMS int64 = 10000

// NpmSource describes an npm dependency.
type NpmSource struct {
	Spec, Name string
	Pinned     bool
}

func NpmCommand(configured []string) (string, []string) {
	if len(configured) == 0 {
		return "npm", nil
	}
	return configured[0], configured[1:]
}
func GitDependencyInstallArgs(configured []string) []string {
	if len(configured) > 0 {
		return []string{"install"}
	}
	return []string{"install", "--omit=dev"}
}
func DiscoverGlobalNpmRoot(command string, args []string) (string, error) {
	full := append([]string{}, args...)
	if command == "bun" {
		full = append(full, "pm", "bin", "-g")
		out, e := RunCommandCapture(command, full, "", 0, nil)
		if e != nil {
			return "", e
		}
		bin := strings.TrimSpace(out)
		parent := filepath.Dir(bin)
		if parent == "." {
			parent = bin
		}
		return filepath.Join(parent, "install", "global", "node_modules"), nil
	}
	full = append(full, "root", "-g")
	out, e := RunCommandCapture(command, full, "", 0, nil)
	return strings.TrimSpace(out), e
}
func LatestNpmVersion(command string, args []string, name string) (string, error) {
	full := append(append([]string{}, args...), "view", name, "version", "--json")
	out, e := RunCommandCapture(command, full, "", time.Duration(NetworkTimeoutMS)*time.Millisecond, nil)
	if e != nil {
		return "", e
	}
	if strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("Empty response from npm view")
	}
	var value any
	if e = json.Unmarshal([]byte(out), &value); e != nil {
		return "", fmt.Errorf("npm view returned invalid JSON: %w", e)
	}
	if s, ok := value.(string); ok {
		return s, nil
	}
	return strings.TrimSpace(out), nil
}
func InstalledNpmVersion(path string) *string {
	data, e := os.ReadFile(filepath.Join(path, "package.json"))
	if e != nil {
		return nil
	}
	var pkg map[string]any
	if json.Unmarshal(data, &pkg) != nil {
		return nil
	}
	s, ok := pkg["version"].(string)
	if !ok {
		return nil
	}
	return &s
}
func ProjectNpmRoot(cwd string) string { return filepath.Join(cwd, ".beehive", "npm") }
func NpmInstallRoot(scope SourceScope, cwd, globalRoot string) string {
	switch scope {
	case ScopeTemporary:
		return temporaryPackageDir("npm", "")
	case ScopeProject:
		return ProjectNpmRoot(cwd)
	default:
		p := filepath.Dir(globalRoot)
		if p == "." {
			return globalRoot
		}
		return p
	}
}
func NpmInstallPath(source NpmSource, scope SourceScope, cwd, globalRoot string) string {
	switch scope {
	case ScopeTemporary:
		return filepath.Join(temporaryPackageDir("npm", ""), "node_modules", source.Name)
	case ScopeProject:
		return filepath.Join(ProjectNpmRoot(cwd), "node_modules", source.Name)
	default:
		return filepath.Join(globalRoot, source.Name)
	}
}
func EnsureNpmProject(root string) error {
	if e := os.MkdirAll(root, 0755); e != nil {
		return e
	}
	if e := EnsureGitignore(root); e != nil {
		return e
	}
	p := filepath.Join(root, "package.json")
	if _, e := os.Stat(p); os.IsNotExist(e) {
		return os.WriteFile(p, []byte("{\n  \"name\": \"beehive-extensions\",\n  \"private\": true\n}\n"), 0644)
	}
	return nil
}
func EnsureGitignore(dir string) error {
	if e := os.MkdirAll(dir, 0755); e != nil {
		return e
	}
	p := filepath.Join(dir, ".gitignore")
	if _, e := os.Stat(p); os.IsNotExist(e) {
		return os.WriteFile(p, []byte("*\n!.gitignore\n"), 0644)
	}
	return nil
}

func temporaryPackageDir(prefix, suffix string) string {
	digest := sha256.Sum256([]byte(prefix + "-" + suffix))
	return filepath.Join(os.TempDir(), "beehive-extensions", prefix, hex.EncodeToString(digest[:4]), suffix)
}

// InstallNpm installs an npm dependency into the configured scope.
func InstallNpm(source NpmSource, scope SourceScope, cwd, globalRoot string, configured []string) error {
	if scope == ScopeUser {
		if globalRoot == "" {
			cmd, args := NpmCommand(configured)
			root, e := DiscoverGlobalNpmRoot(cmd, args)
			if e != nil {
				return e
			}
			globalRoot = root
		}
		cmd, args := NpmCommand(configured)
		args = append(args, "install", "-g", source.Spec)
		return RunCommand(cmd, args, "")
	}
	root := ProjectNpmRoot(cwd)
	if e := EnsureNpmProject(root); e != nil {
		return e
	}
	cmd, args := NpmCommand(configured)
	args = append(args, "install", "--prefix", root, source.Spec)
	return RunCommand(cmd, args, "")
}
func RemoveNpm(source NpmSource, scope SourceScope, cwd, globalRoot string, configured []string) error {
	cmd, args := NpmCommand(configured)
	if scope == ScopeUser {
		args = append(args, "uninstall", "-g", source.Name)
		return RunCommand(cmd, args, "")
	}
	root := ProjectNpmRoot(cwd)
	args = append(args, "uninstall", "--prefix", root, source.Name)
	return RunCommand(cmd, args, "")
}
