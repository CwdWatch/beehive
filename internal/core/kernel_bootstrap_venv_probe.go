package core

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

const runtimeReadyCheck = `import rlm; assert all(callable(getattr(rlm.rlm.inbox, op, None)) for op in ('count', 'read')), "beehive-runtime lacks inbox support"; assert all(callable(getattr(rlm.rlm.workflows, op, None)) for op in ('list', 'describe', 'create', 'run')), "beehive-runtime lacks named workflow support"; import inspect; assert callable(getattr(rlm.rlm, 'release', None)) and 'full' in inspect.signature(rlm.rlm.list_subagents).parameters, "beehive-runtime lacks agent-controlled context or roster support"; import inspect; import rlm; from rlm import McpIntegration; import rlm.mcp as mcp; from rlm.harness import HarnessEntry; _harness_methods = ['create_memory', 'update_memory', 'delete_memory', 'create_skill', 'update_skill', 'delete_skill', 'create_subagent', 'update_subagent', 'delete_subagent', 'create_prompt_note', 'update_prompt_note', 'delete_prompt_note', 'record_refinement']; _mcp_discovery_methods = ['list_plugins', 'search_plugins', 'list_connections', 'search_tools', 'describe_tool']; assert callable(mcp.list_tools); assert callable(mcp.call_tool); assert all(callable(getattr(mcp, _m, None)) for _m in _mcp_discovery_methods), "rlm.mcp is missing MCP discovery methods (list_plugins, search_plugins, list_connections, search_tools, describe_tool); the kernel venv needs a current beehive-runtime"; assert callable(rlm.spawn); assert hasattr(rlm, 'rlm'); assert callable(rlm.rlm.spawn); assert inspect.signature(rlm.spawn).parameters['name'].default is inspect.Parameter.empty; assert not hasattr(rlm, 'run'); assert not hasattr(rlm.rlm, 'run'); assert callable(rlm.end_turn); assert callable(rlm.rlm.end_turn); assert callable(rlm.host_request); assert callable(rlm.find_models); assert callable(rlm.rlm.find_models); assert callable(rlm.create_session); assert callable(rlm.rlm.create_session); assert callable(rlm.progress_note); assert callable(rlm.rlm.progress_note); assert callable(rlm.rename); assert callable(rlm.rlm.rename); assert hasattr(rlm, 'harness'); assert hasattr(rlm, 'get_harness_state'); assert hasattr(rlm.rlm, 'harness'); assert hasattr(rlm.rlm, 'get_harness_state'); assert all(callable(getattr(_harness, _method, None)) for _harness in (rlm.harness, rlm.rlm.harness) for _method in _harness_methods); assert 'reference' in HarnessEntry.__dataclass_fields__; assert 'scope' in HarnessEntry.__dataclass_fields__; assert 'reference' in inspect.signature(rlm.harness.create_skill).parameters; assert 'reference' in inspect.signature(rlm.harness.update_skill).parameters; assert 'global_' in inspect.signature(rlm.harness.create_memory).parameters; assert 'global_' in inspect.signature(rlm.get_harness_state).parameters; assert not hasattr(rlm, 'background'); assert not hasattr(rlm.rlm, 'background'); from rlm.bash import BashHandle, BashResult; assert callable(rlm.bash); assert list(inspect.signature(rlm.bash).parameters) == ['command', 'persistent']; assert callable(rlm.persistent_shells); assert callable(rlm._set_completion_notices_wired); assert all(callable(getattr(BashHandle, _m, None)) for _m in ('tail', 'output', 'poll', 'kill')); assert {'exit_code', 'output', 'duration'} <= set(BashResult.__dataclass_fields__); import rlm.repl as _repl; assert callable(_repl.main); assert callable(_repl.emit); assert callable(_repl.host_request); assert callable(_repl.is_active); assert _repl.PROTOCOL_VERSION == 3; assert callable(rlm.emit); assert not hasattr(rlm, 'HOST_COMM_TARGET'); assert not hasattr(mcp, 'install_shutdown_hook')`

func pythonImports(python, module string) bool {
	return runQuietPython(python, []string{"-c", "import " + module})
}
func runQuietPython(command string, args []string) bool {
	cmd := exec.Command(command, append([]string{"-P", "-s"}, args...)...)
	env := InheritedPythonEnv()
	cmd.Env = mapToEnv(env)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Run() == nil
}
func HasBeehiveRuntime(python string) bool {
	return runQuietPython(python, []string{"-c", runtimeReadyCheck})
}
func MissingRLMExtraImportLabels(python string) []string {
	out := []string{}
	for _, p := range DefaultRLMExtraPackages {
		if !pythonImports(python, p.ImportName) {
			out = append(out, p.PromptLabel)
		}
	}
	return out
}
func MissingPythonSkillImportLabels(python string, skills []KernelPythonSkill) []string {
	out := []string{}
	for _, s := range skills {
		if !pythonImports(python, s.ImportName) {
			out = append(out, s.Name+" ("+s.ImportName+")")
		}
	}
	return out
}

var runtimeProbeMemo = struct {
	sync.Mutex
	paths map[string]string
}{paths: map[string]string{}}

func InstalledPackageDir(venv, packageName string) string {
	candidates := []string{filepath.Join(venv, "Lib", "site-packages", packageName), filepath.Join(venv, "lib", "site-packages", packageName)}
	entries, _ := os.ReadDir(filepath.Join(venv, "lib"))
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "python") {
			candidates = append(candidates, filepath.Join(venv, "lib", e.Name(), "site-packages", packageName))
		}
	}
	for _, p := range candidates {
		if st, e := os.Stat(p); e == nil && st.IsDir() {
			return p
		}
	}
	return ""
}

// missingManagedPythonExtras checks the package entry points installed by uv.
// It does not import packages on the warm path or diagnose broken native dependencies.
func missingManagedPythonExtras(venv string) []PythonExtraPackage {
	var missing []PythonExtraPackage
	for _, pkg := range DefaultRLMExtraPackages {
		dir := InstalledPackageDir(venv, pkg.ImportName)
		if dir != "" {
			if info, err := os.Stat(filepath.Join(dir, "__init__.py")); err == nil && info.Mode().IsRegular() {
				continue
			}
		}
		missing = append(missing, pkg)
	}
	return missing
}

func hashPythonTree(dir string) (string, error) {
	files := []string{}
	if e := CollectPythonFiles(dir, &files); e != nil {
		return "", e
	}
	sort.Strings(files)
	h := sha256.New()
	for _, f := range files {
		rel, e := filepath.Rel(dir, f)
		if e != nil {
			return "", e
		}
		b, e := os.ReadFile(f)
		if e != nil {
			return "", e
		}
		h.Write([]byte(filepath.ToSlash(rel)))
		h.Write([]byte{0})
		h.Write(b)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func InstalledRuntimeIdentity(python, venv string) string {
	h := sha256.New()
	if st, e := os.Stat(python); e == nil {
		modified := st.ModTime().String()
		fmt.Fprintf(h, "py:%s:%d:%s", python, st.Size(), modified)
	} else {
		fmt.Fprintf(h, "py-error:%s:%v", python, e)
	}
	for _, pkg := range []string{"rlm", "beehive_plugin", "dill"} {
		dir := InstalledPackageDir(venv, pkg)
		if dir == "" {
			fmt.Fprintf(h, "%s-missing", pkg)
			continue
		}
		v, e := hashPythonTree(dir)
		if e != nil {
			fmt.Fprintf(h, "%s-error:%v", pkg, e)
		} else {
			fmt.Fprintf(h, "%s:%s", pkg, v)
		}
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}
func RuntimeProbeKey(python, runtimeIdentity, versionRaw, installedIdentity string) string {
	sum := sha256.Sum256([]byte(versionRaw))
	return python + "\x00" + runtimeIdentity + "\x00" + installedIdentity + "\x00sha256:" + hex.EncodeToString(sum[:])
}
func HasBeehiveRuntimeMemoized(python, runtimeIdentity, versionRaw, installedIdentity, venv string) bool {
	key := RuntimeProbeKey(python, runtimeIdentity, versionRaw, installedIdentity)
	runtimeProbeMemo.Lock()
	_, ok := runtimeProbeMemo.paths[key]
	runtimeProbeMemo.Unlock()
	if ok {
		return true
	}
	path := DiskMemoPath(venv)
	if DiskMemoHit(path, key) {
		runtimeProbeMemo.Lock()
		if len(runtimeProbeMemo.paths) >= 16 {
			runtimeProbeMemo.paths = map[string]string{}
		}
		runtimeProbeMemo.paths[key] = path
		runtimeProbeMemo.Unlock()
		return true
	}
	if !HasBeehiveRuntime(python) || !pythonImports(python, "dill") {
		return false
	}
	DiskMemoWrite(path, key)
	runtimeProbeMemo.Lock()
	if len(runtimeProbeMemo.paths) >= 16 {
		runtimeProbeMemo.paths = map[string]string{}
	}
	runtimeProbeMemo.paths[key] = path
	runtimeProbeMemo.Unlock()
	return true
}
func InvalidateRuntimeProbeCache() {
	runtimeProbeMemo.Lock()
	paths := []string{}
	for _, p := range runtimeProbeMemo.paths {
		paths = append(paths, p)
	}
	runtimeProbeMemo.paths = map[string]string{}
	runtimeProbeMemo.Unlock()
	for _, p := range paths {
		DiskMemoInvalidate(p)
	}
}
