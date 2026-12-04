package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type PythonExtraPackage struct{ UVArg, ImportName, PromptLabel string }

var DefaultRLMExtraPackages = [...]PythonExtraPackage{
	{"requests", "requests", "requests"}, {"httpx", "httpx", "httpx"}, {"pyyaml", "yaml", "yaml (PyYAML)"},
	{"tomli", "tomli", "tomli"}, {"python-dotenv", "dotenv", "dotenv (python-dotenv)"}, {"pandas", "pandas", "pandas"},
	{"numpy", "numpy", "numpy"}, {"scipy", "scipy", "scipy"}, {"beautifulsoup4", "bs4", "bs4 (Beautiful Soup)"},
	{"lxml", "lxml", "lxml"}, {"pydantic", "pydantic", "pydantic"}, {"tyro", "tyro", "tyro"},
}

func DefaultRLMExtraUVArgs() []string {
	out := make([]string, 0, len(DefaultRLMExtraPackages))
	for _, p := range DefaultRLMExtraPackages {
		out = append(out, p.UVArg)
	}
	return out
}
func DefaultRLMExtraImportLabels() []string {
	out := make([]string, 0, len(DefaultRLMExtraPackages))
	for _, p := range DefaultRLMExtraPackages {
		out = append(out, p.PromptLabel)
	}
	return out
}

type KernelBootstrapProgressHandler func(string)
type EnsureKernelPythonOptions struct {
	PythonSkills []KernelPythonSkill
	OnProgress   KernelBootstrapProgressHandler
}

func (o EnsureKernelPythonOptions) Report(message string) {
	if o.OnProgress != nil {
		o.OnProgress(message)
	} else {
		fmt.Fprintln(os.Stderr, message)
	}
}

type bootstrapOutcome struct {
	path string
	err  error
}
type bootstrapPromise struct {
	done   chan struct{}
	result bootstrapOutcome
}

var inFlightBootstraps = struct {
	sync.Mutex
	entries map[string]*bootstrapPromise
}{entries: make(map[string]*bootstrapPromise)}

func EnsureKernelPython(options EnsureKernelPythonOptions) (string, error) {
	cwd, _ := os.Getwd()
	return EnsureKernelPythonForProject(options, cwd)
}
func EnsureKernelPythonForProject(options EnsureKernelPythonOptions, project string) (string, error) {
	skills := NormalizePythonSkills(options.PythonSkills)
	encoded, _ := json.Marshal(skills)
	key := strings.Join([]string{project, os.Getenv("BEEHIVE_KERNEL_PYTHON"), os.Getenv("BEEHIVE_KERNEL_VENV"), os.Getenv("HOME"), os.Getenv("XDG_DATA_HOME"), string(encoded)}, "\x00")
	inFlightBootstraps.Lock()
	if p := inFlightBootstraps.entries[key]; p != nil {
		inFlightBootstraps.Unlock()
		<-p.done
		return p.result.path, p.result.err
	}
	p := &bootstrapPromise{done: make(chan struct{})}
	inFlightBootstraps.entries[key] = p
	inFlightBootstraps.Unlock()
	path, err := ensureKernelPythonUncached(options, skills, project)
	inFlightBootstraps.Lock()
	p.result = bootstrapOutcome{path, err}
	delete(inFlightBootstraps.entries, key)
	close(p.done)
	inFlightBootstraps.Unlock()
	return path, err
}
func ensureKernelPythonUncached(options EnsureKernelPythonOptions, skills []BootstrapPythonSkill, project string) (string, error) {
	if override := os.Getenv("BEEHIVE_KERNEL_PYTHON"); override != "" {
		python := expandKernelHome(override)
		missing := []string{}
		if !HasBeehiveRuntime(python) {
			missing = append(missing, "a current beehive-runtime (including rlm.release, configurable rlm.list_subagents, and harness CRUD)")
		}
		if len(missing) == 0 {
			extras := MissingRLMExtraImportLabels(python)
			if len(extras) > 0 {
				missing = append(missing, "default Python packages ("+strings.Join(extras, ", ")+")")
			}
		}
		if len(missing) == 0 && len(options.PythonSkills) > 0 {
			absent := MissingPythonSkillImportLabels(python, options.PythonSkills)
			if len(absent) > 0 {
				options.Report("Warning: Python skills unavailable in BEEHIVE_KERNEL_PYTHON and will be disabled: " + strings.Join(absent, ", "))
			}
		}
		if len(missing) == 0 {
			return python, nil
		}
		return "", fmt.Errorf("BEEHIVE_KERNEL_PYTHON points to a Python missing %s: %s", strings.Join(missing, " and "), python)
	}
	venv, err := ResolveWritableKernelVenvDir()
	if err != nil {
		return "", err
	}
	return ensureKernelVenv(options, skills, venv, project)
}
func ensureKernelVenv(options EnsureKernelPythonOptions, skills []BootstrapPythonSkill, venv, project string) (string, error) {
	python := KernelVenvPython(venv)
	source, err := RequireRuntimeSourceDir()
	if err != nil {
		return "", formatBootstrapFailure(err)
	}
	identity, err := HashRuntimeSource(source)
	if err != nil {
		return "", formatBootstrapFailure(err)
	}
	if KernelReady(python, venv, identity, skills) {
		return python, nil
	}
	lock, err := AcquireBootstrapLock(venv)
	if err != nil {
		if LockCreationDenied(err) {
			return unwritableKernelVenv(options, python, venv, identity, err)
		}
		return "", err
	}
	defer lock.Close()
	if KernelReady(python, venv, identity, skills) {
		return python, nil
	}
	if KernelBaseReady(python, venv, identity) {
		uv, e := EnsureUV(project)
		if e != nil {
			return "", e
		}
		if e = SyncPythonSkills(uv, project, venv, python, source, identity, skills, options); e != nil {
			return "", formatBootstrapFailure(e)
		}
		options.Report("✓ ready")
		return python, nil
	}
	hadVenv := false
	if _, e := os.Stat(venv); e == nil {
		hadVenv = true
	}
	options.Report("› setting up python kernel (one-time, ~30s)…")
	if hadVenv {
		options.Report("rebuilding kernel venv")
		if e := os.RemoveAll(venv); e != nil {
			return "", formatBootstrapFailure(fmt.Errorf("removing %s: %w", venv, e))
		}
	}
	if err = BootstrapVenv(venv, source, identity, skills, options, project); err != nil {
		return "", formatBootstrapFailure(err)
	}
	options.Report("✓ ready")
	return python, nil
}
func unwritableKernelVenv(options EnsureKernelPythonOptions, python, venv, identity string, lockErr error) (string, error) {
	if !KernelBaseReady(python, venv, identity) {
		return "", fmt.Errorf("cannot set up the Python kernel runtime: the kernel venv at %s is not writable by this user and does not hold a current runtime. Set BEEHIVE_KERNEL_VENV to a writable directory, or set BEEHIVE_KERNEL_PYTHON to a Python with a current beehive-runtime and the default Python packages installed. (%v)", venv, lockErr)
	}
	missing := MissingPythonSkillImportLabels(python, options.PythonSkills)
	if len(missing) > 0 {
		options.Report("Warning: Python skills unavailable in " + venv + " and will be disabled: " + strings.Join(missing, ", "))
	}
	return python, nil
}
func formatBootstrapFailure(err error) error {
	message := fmt.Sprintf("Failed to set up the Python kernel runtime. %v\nFirst-time setup needs the bundled local runtime and internet to install uv, Python, and default Python packages; once set up, Beehive runs offline. An interrupted runtime upgrade needs network once more, so re-run this while online. Set BEEHIVE_KERNEL_PYTHON to a Python with a current beehive-runtime and default Python packages installed to skip auto-bootstrap.", err)
	if PackagedRuntimeDir() == "" {
		message += fmt.Sprintf("\nThe packaged beehive-runtime directory was not found (looked next to the executable at %s and BEEHIVE_PACKAGE_DIR); reinstall Beehive so the kernel runtime ships beside the binary.", PackageDir())
	}
	return errors.New(message)
}
func InvalidateRuntimeProbeCache(venv string)   { DiskMemoInvalidate(DiskMemoPath(venv)) }
func KernelVenvDirPublic() string               { return KernelVenvDir() }
func KernelVenvPythonPublic(venv string) string { return KernelVenvPython(venv) }
func ParseUnavailableSkillReport(stdout string) []UnavailablePythonSkill {
	return ParseUnavailablePythonSkills(stdout)
}
