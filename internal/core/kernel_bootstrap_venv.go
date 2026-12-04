package core

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

const pythonVersion = "3.11"
const BootstrapLockName = ".bootstrap.lock"
const BootstrapLockRetryMS = 100
const BootstrapLockStaleWithoutPIDMS = 30000

type UvCommand struct {
	Executable string
	Project    *string
}

func runBootstrapCommand(command UvCommand, args []string) error {
	cmd := exec.Command(command.Executable, append([]string{"--no-config"}, args...)...)
	hideKernelProcess(cmd)
	cmd.Stdin = nil
	env := InheritedPythonEnv()
	SanitizeUVPath(env, command.Project)
	if runtime.GOOS == "windows" {
		env["PYTHONUTF8"] = "1"
	}
	cmd.Env = mapToEnv(env)
	if e := cmd.Run(); e != nil {
		if x, ok := e.(*exec.ExitError); ok {
			return fmt.Errorf("%s %s failed with exit code %d", command.Executable, strings.Join(args, " "), x.ExitCode())
		}
		return fmt.Errorf("failed to spawn %s: %w", command.Executable, e)
	}
	return nil
}
func mapToEnv(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}
func BootstrapVenv(venv, sourceDir, runtimeIdentity string, skills []BootstrapPythonSkill, options EnsureKernelPythonOptions, project string) error {
	if err := os.MkdirAll(filepath.Dir(venv), 0700); err != nil {
		return err
	}
	uv, e := EnsureUV(&project)
	if e != nil {
		return e
	}
	python := KernelVenvPython(venv)
	install := []string{"pip", "install", "--python", python, sourceDir, "--reinstall-package", "beehive-runtime", StateSnapshotRequirement}
	install = append(install, DefaultRLMExtraUVArgs()...)
	if e = runBootstrapCommand(uv, []string{"python", "install", pythonVersion}); e != nil {
		return e
	}
	if e = runBootstrapCommand(uv, []string{"venv", venv, "--python", pythonVersion, "--managed-python", "--seed"}); e != nil {
		return e
	}
	if e = runBootstrapCommand(uv, install); e != nil {
		return e
	}
	return SyncPythonSkills(uv, &project, venv, python, sourceDir, runtimeIdentity, skills, options)
}
func displacesInstall(existing, skill BootstrapPythonSkill) bool {
	return existing.PackagePath != skill.PackagePath && (existing.ImportName == skill.ImportName || normalizeProjectName(ReadPythonSkillProjectName(existing)) == normalizeProjectName(ReadPythonSkillProjectName(skill)))
}
func SyncPythonSkills(uv UvCommand, project *string, venv, python, sourceDir, runtimeIdentity string, skills []BootstrapPythonSkill, options EnsureKernelPythonOptions) error {
	version := ReadBootstrapVersion(venv)
	installed := map[string]BootstrapPythonSkill{}
	if version != nil {
		for _, x := range version.PythonSkills {
			if st, e := os.Stat(x.PackagePath); e == nil && st.IsDir() {
				installed[bootstrapSkillKey(x)] = x
			}
		}
	}
	missing := []BootstrapPythonSkill{}
	for _, s := range skills {
		old, ok := installed[bootstrapSkillKey(s)]
		if ok && old.PyprojectPath == s.PyprojectPath && old.PyprojectHash == s.PyprojectHash {
			continue
		}
		missing = append(missing, s)
	}
	if len(missing) > 0 {
		shadowing := []string{}
		for _, s := range missing {
			for key, old := range installed {
				if !displacesInstall(old, s) {
					continue
				}
				oldProject := ReadPythonSkillProjectName(old)
				if normalizeProjectName(oldProject) != normalizeProjectName(ReadPythonSkillProjectName(s)) && !containsString(shadowing, oldProject) {
					shadowing = append(shadowing, oldProject)
				}
				delete(installed, key)
			}
		}
		if len(shadowing) > 0 {
			args := []string{"pip", "uninstall", "--python", python}
			args = append(args, shadowing...)
			if e := runBootstrapCommand(uv, args); e != nil {
				options.Report(fmt.Sprintf("Warning: failed to uninstall the Python skill distributions this sync replaces (%v): %v", shadowing, e))
			}
		}
		args := []string{"pip", "install", "--python", python, sourceDir}
		for _, s := range missing {
			args = append(args, "--editable", s.PackagePath)
		}
		if e := runBootstrapCommand(uv, args); e == nil {
			for _, s := range missing {
				installed[bootstrapSkillKey(s)] = s
			}
		} else {
			for _, s := range missing {
				retry := []string{"pip", "install", "--python", python, sourceDir, "--editable", s.PackagePath}
				if retryErr := runBootstrapCommand(uv, retry); retryErr == nil {
					installed[bootstrapSkillKey(s)] = s
				} else {
					options.Report(fmt.Sprintf("Warning: Python skill %s failed to install and will be unavailable: %v", s.ImportName, retryErr))
				}
			}
		}
	}
	merged := make([]BootstrapPythonSkill, 0, len(installed))
	for _, s := range installed {
		merged = append(merged, s)
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].PackagePath != merged[j].PackagePath {
			return merged[i].PackagePath < merged[j].PackagePath
		}
		return merged[i].ImportName < merged[j].ImportName
	})
	return WriteBootstrapVersion(venv, runtimeIdentity, merged)
}
func containsString(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
func KernelBaseReady(python, venv, runtimeIdentity string) bool {
	version, raw := ReadBootstrapVersionRaw(venv)
	return BootstrapBaseVersionCurrent(version, runtimeIdentity) && HasBeehiveRuntimeMemoized(python, runtimeIdentity, raw, InstalledRuntimeIdentity(python, venv), venv)
}
func KernelReady(python, venv, runtimeIdentity string, skills []BootstrapPythonSkill) bool {
	version, raw := ReadBootstrapVersionRaw(venv)
	return BootstrapVersionCurrent(version, runtimeIdentity, skills) && HasBeehiveRuntimeMemoized(python, runtimeIdentity, raw, InstalledRuntimeIdentity(python, venv), venv)
}
