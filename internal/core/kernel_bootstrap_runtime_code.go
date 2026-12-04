package core

import (
	"bytes"
	"encoding/json"
	"strings"
)

const PythonSkillImportErrorReportMarker = "__BEEHIVE_PYTHON_SKILL_IMPORT_ERRORS__"

type UnavailablePythonSkill struct {
	ImportName string
	Error      string
}
type KernelPythonSkill struct{ Name, ImportName, PackagePath, PyprojectPath string }

func ParseUnavailablePythonSkills(stdout string) []UnavailablePythonSkill {
	i := strings.Index(stdout, PythonSkillImportErrorReportMarker)
	if i < 0 {
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(strings.TrimSpace(stdout[i+len(PythonSkillImportErrorReportMarker):])), &m) != nil {
		return nil
	}
	var out []UnavailablePythonSkill
	for k, v := range m {
		var s string
		if json.Unmarshal(v, &s) == nil && s != "" {
			out = append(out, UnavailablePythonSkill{k, s})
		}
	}
	return out
}

const bootstrapHeader = `import asyncio
import os as _beehive_os

_beehive_os.environ["NO_COLOR"] = "1"`
const bootstrapHead = `try:
    import rlm as _beehive_rlm_module
    rlm = _beehive_rlm_module.rlm
    bash = _beehive_rlm_module.bash
    import rlm.mcp as mcp
`
const bootstrapTail = `except Exception as _beehive_rlm_error:
    _BEEHIVE_RLM_IMPORT_ERROR = str(_beehive_rlm_error)

    class _BeehiveMissingRlm:
        def _raise_missing(self):
            raise RuntimeError(
                "beehive-runtime is not installed in this kernel. "
                "Remove ~/.beehive/kernel-venv so beehive can rebuild it, or set "
                "BEEHIVE_KERNEL_PYTHON to a kernel environment with beehive-runtime installed. "
                f"Import error: {_BEEHIVE_RLM_IMPORT_ERROR}"
            )
        async def spawn(self, prompt, **kwargs): self._raise_missing()
        async def find_models(self, query="", limit=8): self._raise_missing()
        async def create_session(self, prompt, **kwargs): self._raise_missing()
        async def list_subagents(self): self._raise_missing()
        async def delete_subagent(self, target): self._raise_missing()
    rlm = _BeehiveMissingRlm()
    def bash(command, persistent=False): rlm._raise_missing()
`

func BuildRlmBootstrapCode(skills []KernelPythonSkill, bashNoticesWired bool) string {
	var b strings.Builder
	b.WriteString(bootstrapHeader)
	b.WriteString("\n\n")
	b.WriteString(bootstrapHead)
	if bashNoticesWired {
		b.WriteString("    _beehive_rlm_module._set_completion_notices_wired(True)\n")
	}
	b.WriteString(bootstrapTail)
	base := b.String()
	seen := map[string]bool{}
	names := []string{}
	for _, s := range skills {
		if !seen[s.ImportName] {
			seen[s.ImportName] = true
			names = append(names, s.ImportName)
		}
	}
	if len(names) == 0 {
		return base
	}
	j, _ := json.Marshal(names)
	return strings.TrimSpace(base) + `

import importlib as _beehive_importlib
import inspect as _beehive_inspect
import sys as _beehive_sys
import types as _beehive_types
class _BeehiveCallableSkillModule(_beehive_types.ModuleType):
    async def __call__(self, *args, **kwargs):
        result = self.run(*args, **kwargs)
        if _beehive_inspect.isawaitable(result): return await result
        return result
class _BeehiveUnavailableSkill:
    def __init__(self, name, error): self.__name__=name; self._beehive_import_error=error; self.__doc__=f"Python skill {name} is unavailable: {error}"
    async def run(self,*args,**kwargs): raise RuntimeError(f"Python skill {self.__name__} is unavailable in this kernel. Import error: {self._beehive_import_error}")
    async def __call__(self,*args,**kwargs): return await self.run()
    def __repr__(self): return f"<unavailable Python skill {self.__name__!r}: {self._beehive_import_error}>"
def _beehive_wrap_skill_module(module):
    run=getattr(module,"run",None)
    if not callable(run): return module
    if isinstance(module,_BeehiveCallableSkillModule): return module
    wrapped=_BeehiveCallableSkillModule(module.__name__); wrapped.__dict__.update(module.__dict__)
    try: wrapped.__signature__=_beehive_inspect.signature(run)
    except Exception: pass
    doc=getattr(run,"__doc__",None)
    if doc: wrapped.__doc__=doc
    _beehive_sys.modules[module.__name__]=wrapped
    return wrapped
_BEEHIVE_SKILL_IMPORT_ERRORS={}
for _beehive_skill_name in ` + string(j) + `:
    try: globals()[_beehive_skill_name]=_beehive_wrap_skill_module(_beehive_importlib.import_module(_beehive_skill_name))
    except Exception as _beehive_skill_error:
        _beehive_skill_error_text=str(_beehive_skill_error) or type(_beehive_skill_error).__name__
        _BEEHIVE_SKILL_IMPORT_ERRORS[_beehive_skill_name]=_beehive_skill_error_text
        globals()[_beehive_skill_name]=_BeehiveUnavailableSkill(_beehive_skill_name,_beehive_skill_error_text)
if _BEEHIVE_SKILL_IMPORT_ERRORS:
    import json as _beehive_json
    print("` + PythonSkillImportErrorReportMarker + `"+_beehive_json.dumps(_BEEHIVE_SKILL_IMPORT_ERRORS))`
}
func string(b []byte) string { return string(bytes.TrimSpace(b)) }
